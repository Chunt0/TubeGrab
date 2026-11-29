"""The models (on the GPU, else the CPU): CLAP (audio and text in one space) and MERT (music understanding)."""

import threading
import time

import numpy as np
import torch

from .config import CLAP_MODEL, CLAP_REVISION, MERT_MODEL, MERT_REVISION, WINDOW_S, torch_threads

GPU = torch.cuda.is_available()
DEVICE = "cuda" if GPU else "cpu"
_lock = threading.Lock()


def precision(gpu: bool) -> torch.dtype:
    """MERT's number format: 16-bit on a GPU; 32-bit on a CPU, which emulates 16-bit
    floats without native support (49 s a song against 7.5 s, same vectors)."""
    return torch.float16 if gpu else torch.float32


DTYPE = precision(GPU)
torch.set_num_threads(torch_threads(GPU))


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


LO, HI = range(0, 8), range(16, 24)     # MERT's 24 layers: the first third and the last


class Mert:
    """MERT-v1-330M at 24 kHz. Low layers carry the sound itself (timbre, pitch,
    attack), high layers what it adds up to (style, structure), so they are kept
    apart: for a window, `mert_lo` and `mert_hi` are those layers' outputs averaged
    over time and then over the layers, and `mert_tex` is how much the low layers
    move over the 10 s (their spread over time): steady pads against busy, changing
    parts. The layers are caught with hooks: transformers 5 no longer passes this
    model's hidden states back."""

    def __init__(self):
        from transformers import AutoModel
        self.model = AutoModel.from_pretrained(MERT_MODEL, trust_remote_code=True, revision=MERT_REVISION)
        self.model = self.model.to(DEVICE, DTYPE).eval()
        self.caught: list[torch.Tensor] = []
        for layer in self.model.encoder.layers:
            layer.register_forward_hook(lambda m, i, o: self.caught.append(o[0] if isinstance(o, tuple) else o))

    @torch.no_grad()
    def audio(self, wins48: np.ndarray, batch: int = 16) -> dict[str, np.ndarray]:
        """(n windows at 48 kHz) → {"mert_lo", "mert_hi", "mert_tex"}: (n, 1024) each, unit length."""
        import torchaudio.functional as AF
        out: dict[str, list] = {}
        for i in range(0, len(wins48), batch):
            x = torch.from_numpy(np.ascontiguousarray(wins48[i:i + batch])).to(DEVICE)
            x = AF.resample(x, 48000, 24000)[:, :WINDOW_S * 24000]
            # the feature extractor's normalisation (zero mean, unit variance per window)
            x = (x - x.mean(1, keepdim=True)) / torch.sqrt(x.var(1, keepdim=True) + 1e-7)
            self.caught.clear()
            self.model(x.to(DTYPE))
            h = self.caught
            lo = torch.stack([h[k].float().mean(1) for k in LO], 1).mean(1)
            hi = torch.stack([h[k].float().mean(1) for k in HI], 1).mean(1)
            tex = torch.stack([h[k].float().std(1) for k in LO], 1).mean(1)
            for k, v in (("mert_lo", lo), ("mert_hi", hi), ("mert_tex", tex)):
                out.setdefault(k, []).append(v.cpu().numpy())
            self.caught.clear()
        return {k: _unit(np.concatenate(v)) for k, v in out.items()}


class Embedder:
    """Both models, loaded on first use and let go after `idle` seconds without
    indexing (ComfyUI shares the GPU). CLAP's text side stays for searches."""

    def __init__(self, idle: float = 600):
        self.idle, self.clap, self.mert, self.used = idle, None, None, 0.0

    def _load(self, mert: bool):
        if self.clap is None:
            self.clap = Clap()      # also for searches, so it's always loaded
        if mert and self.mert is None:
            self.mert = Mert()
        self.used = time.time()

    def songs(self, wins_per_song: list[np.ndarray], models=("clap", "mert")) -> list[dict[str, np.ndarray]]:
        """For each song's windows: {"clap": 512, "mert_lo" / "mert_hi" / "mert_tex": 1024},
        the windows averaged; `models`: which of the two to run."""
        with _lock:
            self._load(mert="mert" in models)
            flat = np.concatenate(wins_per_song)
            per: dict[str, np.ndarray] = {}
            if "clap" in models:
                per["clap"] = self.clap.audio(flat)
            if "mert" in models:
                per.update(self.mert.audio(flat))
            out, i = [], 0
            for w in wins_per_song:
                n = len(w)
                out.append({k: _unit(v[i:i + n].mean(0)) for k, v in per.items()})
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
