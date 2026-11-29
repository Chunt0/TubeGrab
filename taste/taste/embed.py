"""GPU side: CLAP (audio and text in one space) and MERT (music understanding)."""

import threading
import time

import numpy as np
import torch

from .config import CLAP_MODEL, CLAP_REVISION, MERT_MODEL, MERT_REVISION, WINDOW_S

DEVICE = "cuda" if torch.cuda.is_available() else "cpu"
_lock = threading.Lock()
torch.set_num_threads(4)    # the GPU does the work; idle CPU threads would only spin against the workers


def _unit(x: np.ndarray) -> np.ndarray:
    return x / (np.linalg.norm(x, axis=-1, keepdims=True) + 1e-9)


class Clap:
    def __init__(self):
        from transformers import ClapModel, ClapProcessor
        self.model = ClapModel.from_pretrained(CLAP_MODEL, revision=CLAP_REVISION).to(DEVICE).eval()
        self.proc = ClapProcessor.from_pretrained(CLAP_MODEL, revision=CLAP_REVISION)
        fe = self.proc.feature_extractor
        self.fb = torch.tensor(fe.mel_filters_slaney, dtype=torch.float32, device=DEVICE)    # (513, 64)
        self.window = torch.hann_window(fe.fft_window_size, periodic=True, device=DEVICE)
        self.hop, self.n_fft = fe.hop_length, fe.fft_window_size

    def mel(self, x: torch.Tensor) -> torch.Tensor:
        """CLAP's input features on the GPU: the same log-mel spectrogram as its feature
        extractor (rand_trunc, 10 s windows; checked equal to 0.0003 dB). The extractor
        does it in NumPy on many threads, which next to the indexing workers was the
        slowest step of all."""
        X = torch.stft(x, n_fft=self.n_fft, hop_length=self.hop, win_length=self.n_fft, window=self.window,
                       center=True, pad_mode="reflect", return_complex=True)
        mel = torch.clamp((X.abs() ** 2).transpose(1, 2) @ self.fb, min=1e-10)
        return (10 * torch.log10(mel))[:, None]

    @torch.no_grad()
    def audio(self, wins: np.ndarray, batch: int = 32) -> np.ndarray:
        """(n, 48 kHz samples, WINDOW_S long) → (n, 512), unit length."""
        out = []
        for i in range(0, len(wins), batch):
            x = torch.from_numpy(np.ascontiguousarray(wins[i:i + batch])).to(DEVICE)
            feats = self.mel(x)
            longer = torch.zeros((len(x), 1), dtype=torch.bool, device=DEVICE)
            o = self.model.get_audio_features(input_features=feats, is_longer=longer)
            out.append(o.pooler_output.float().cpu().numpy())
        return _unit(np.concatenate(out))

    @torch.no_grad()
    def text(self, texts: list[str]) -> np.ndarray:
        inp = self.proc(text=texts, return_tensors="pt", padding=True)
        o = self.model.get_text_features(**{k: v.to(DEVICE) for k, v in inp.items()})
        return _unit(o.pooler_output.float().cpu().numpy())


class Mert:
    """MERT-v1-330M at 24 kHz. A window's vector: every layer's output averaged over
    time, then over layers (low layers carry timbre, high ones structure and style).
    The layers are caught with hooks: transformers 5 no longer passes this model's
    hidden states back."""

    def __init__(self):
        from transformers import AutoModel
        self.model = AutoModel.from_pretrained(MERT_MODEL, trust_remote_code=True, revision=MERT_REVISION)
        self.model = self.model.to(DEVICE).eval().half()
        self.caught: list[torch.Tensor] = []
        for layer in self.model.encoder.layers:
            layer.register_forward_hook(lambda m, i, o: self.caught.append(o[0] if isinstance(o, tuple) else o))

    @torch.no_grad()
    def audio(self, wins48: np.ndarray, batch: int = 16) -> np.ndarray:
        import torchaudio.functional as AF
        out = []
        for i in range(0, len(wins48), batch):
            x = torch.from_numpy(np.ascontiguousarray(wins48[i:i + batch])).to(DEVICE)
            x = AF.resample(x, 48000, 24000)[:, :WINDOW_S * 24000]
            # the feature extractor's normalisation (zero mean, unit variance per window)
            x = (x - x.mean(1, keepdim=True)) / torch.sqrt(x.var(1, keepdim=True) + 1e-7)
            self.caught.clear()
            self.model(x.half())
            layers = torch.stack([h.float().mean(1) for h in self.caught], 1)   # (b, 24, 1024)
            out.append(layers.mean(1).cpu().numpy())
        return _unit(np.concatenate(out))


class Embedder:
    """Both models, loaded on first use and let go after `idle` seconds without
    indexing (ComfyUI shares the GPU). CLAP's text side stays for searches."""

    def __init__(self, idle: float = 600):
        self.idle, self.clap, self.mert, self.used = idle, None, None, 0.0

    def _load(self, mert: bool):
        if self.clap is None:
            self.clap = Clap()
        if mert and self.mert is None:
            self.mert = Mert()
        self.used = time.time()

    def songs(self, wins_per_song: list[np.ndarray]) -> list[dict[str, np.ndarray]]:
        """For each song's windows: {"clap": 512, "mert": 1024}, the windows averaged."""
        with _lock:
            self._load(mert=True)
            flat = np.concatenate(wins_per_song)
            c, m = self.clap.audio(flat), self.mert.audio(flat)
            out, i = [], 0
            for w in wins_per_song:
                n = len(w)
                out.append({"clap": _unit(c[i:i + n].mean(0)), "mert": _unit(m[i:i + n].mean(0))})
                i += n
            self.used = time.time()
            return out

    def text(self, texts: list[str]) -> np.ndarray:
        with _lock:
            self._load(mert=False)
            return self.clap.text(texts)

    def release_idle(self) -> None:
        with _lock:
            if self.mert is not None and time.time() - self.used > self.idle:
                self.mert = None
                torch.cuda.empty_cache()
