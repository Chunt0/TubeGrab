"""ChordFormer (Akram et al., IEEE TASLP 2026): a Conformer over a CQT that predicts chord
components (root/triad, bass, 7th, 9th, 11th, 13th). Five fold models are averaged and an
HMM decodes the chord sequence, as the authors' chord_recognition.py does.

The network is rebuilt here so that the published checkpoints load with strict=True; the
Conformer blocks follow torchaudio's (BSD-2), as the original does. Feature extraction
matches the original CQTV2: mono 22.05 kHz, hybrid CQT from F#0, 36 bins per octave,
288 bins, hop 512, in dB relative to the song's maximum, bins 18-269 fed to the model."""

from __future__ import annotations

import numpy as np

SR = 22050
HOP = 512
FRAME_SECONDS = HOP / SR
SPEC_DIM = 252
SPEC_OFFSET = 18  # SHIFT_HIGH * SHIFT_STEP in the original: the unshifted window of the CQT
TRIAD_LIMIT, SEVENTH_LIMIT, NINTH_LIMIT, ELEVENTH_LIMIT, THIRTEENTH_LIMIT = 6, 3, 3, 2, 2
BASS_SLICE_BEGIN = TRIAD_LIMIT * 12 + 1


def features(mono_22k: np.ndarray) -> np.ndarray:
    """(frames, 252) float32 CQT in dB, the model's input."""
    import librosa

    c = librosa.hybrid_cqt(mono_22k, sr=SR, bins_per_octave=36, fmin=librosa.note_to_hz("F#0"),
                           n_bins=288, tuning=None, hop_length=HOP).T
    c = librosa.amplitude_to_db(np.abs(c).astype(np.float32), ref=np.max)
    return np.ascontiguousarray(c[:, SPEC_OFFSET:SPEC_OFFSET + SPEC_DIM], dtype=np.float32)


def to_mono_22k(stereo_44k: np.ndarray) -> np.ndarray:
    """Downmix and resample as librosa.load(sr=22050, mono=True) did for the original
    (librosa 0.9's default resampler, kaiser_best)."""
    import librosa

    mono = stereo_44k.mean(axis=1) if stereo_44k.ndim == 2 else stereo_44k
    return librosa.resample(np.ascontiguousarray(mono, dtype=np.float32), orig_sr=44100, target_sr=SR, res_type="kaiser_best")


def build_network():
    import torch
    from torch import nn

    class ConvolutionModule(nn.Module):
        def __init__(self, dim, kernel, dropout):
            super().__init__()
            self.layer_norm = nn.LayerNorm(dim)
            self.sequential = nn.Sequential(
                nn.Conv1d(dim, 2 * dim, 1, bias=True), nn.GLU(dim=1),
                nn.Conv1d(dim, dim, kernel, padding=(kernel - 1) // 2, groups=dim, bias=True),
                nn.GroupNorm(num_groups=1, num_channels=dim), nn.SiLU(),
                nn.Conv1d(dim, dim, 1, bias=True), nn.Dropout(dropout))

        def forward(self, x):  # (B, T, D)
            return self.sequential(self.layer_norm(x).transpose(1, 2)).transpose(1, 2)

    class FeedForward(nn.Module):
        def __init__(self, dim, hidden, dropout):
            super().__init__()
            self.sequential = nn.Sequential(nn.LayerNorm(dim), nn.Linear(dim, hidden), nn.SiLU(), nn.Dropout(dropout),
                                            nn.Linear(hidden, dim), nn.Dropout(dropout))

        def forward(self, x):
            return self.sequential(x)

    class ConformerLayer(nn.Module):  # convolution first, GroupNorm (the ChordFormer configuration)
        def __init__(self, dim, ffn, heads, kernel, dropout=0.1):
            super().__init__()
            self.ffn1 = FeedForward(dim, ffn, dropout)
            self.self_attn_layer_norm = nn.LayerNorm(dim)
            self.self_attn = nn.MultiheadAttention(dim, heads, dropout=dropout)
            self.self_attn_dropout = nn.Dropout(dropout)
            self.conv_module = ConvolutionModule(dim, kernel, dropout)
            self.ffn2 = FeedForward(dim, ffn, dropout)
            self.final_layer_norm = nn.LayerNorm(dim)

        def forward(self, x):  # (T, B, D)
            x = self.ffn1(x) * 0.5 + x
            x = x + self.conv_module(x.transpose(0, 1)).transpose(0, 1)
            r = x
            y = self.self_attn_layer_norm(x)
            y, _ = self.self_attn(query=y, key=y, value=y, need_weights=False)
            x = self.self_attn_dropout(y) + r
            x = self.ffn2(x) * 0.5 + x
            return self.final_layer_norm(x)

    class ChordConformer(nn.Module):
        def __init__(self):
            super().__init__()
            self.conformer_layers = nn.ModuleList([ConformerLayer(256, 1024, 16, 31) for _ in range(4)])
            self.output_layer = nn.Linear(256, 100)

        def forward(self, x):  # (B, T, D)
            x = x.transpose(0, 1)
            for layer in self.conformer_layers:
                x = layer(x)
            return self.output_layer(x.transpose(0, 1))

    class ChordNet(nn.Module):
        def __init__(self):
            super().__init__()
            self.chordfor = ChordConformer()
            # present in the checkpoints though forward() never uses it
            self.final_fc1 = nn.Linear(192, 100)

        def forward(self, x):  # (B, T, 252) -> six (B*T, classes) logits
            b, t = x.shape[0], x.shape[1]
            x = torch.nn.functional.pad(x, (0, 4), "constant", 0)
            x = self.chordfor(x.float()).reshape(b * t, 100)
            bass_end = BASS_SLICE_BEGIN + 12 + 1
            seventh_end = bass_end + SEVENTH_LIMIT + 1
            ninth_end = seventh_end + NINTH_LIMIT + 1
            eleventh_end = ninth_end + ELEVENTH_LIMIT + 1
            thirteenth_end = eleventh_end + THIRTEENTH_LIMIT + 1
            return (x[:, :BASS_SLICE_BEGIN], x[:, BASS_SLICE_BEGIN:bass_end], x[:, bass_end:seventh_end],
                    x[:, seventh_end:ninth_end], x[:, ninth_end:eleventh_end], x[:, eleventh_end:thirteenth_end])

    return ChordNet()


class Ensemble:
    """The five fold models, loaded once."""

    def __init__(self, checkpoint_paths, device: str):
        import torch

        self.device = torch.device(device)
        self.nets = []
        for path in checkpoint_paths:
            net = build_network()
            state = torch.load(path, map_location="cpu", weights_only=True)
            net.load_state_dict(state["net"], strict=True)
            self.nets.append(net.to(self.device).eval())

    def probabilities(self, cqt: np.ndarray) -> list[np.ndarray]:
        """The six component distributions per frame, averaged over the folds."""
        import torch
        import torch.nn.functional as F

        x = torch.from_numpy(cqt).to(self.device).view(1, cqt.shape[0], SPEC_DIM)
        total = None
        with torch.inference_mode():
            for net in self.nets:
                probs = [F.softmax(o, dim=1).cpu().numpy() for o in net(x)]
                total = probs if total is None else [a + b for a, b in zip(total, probs)]
        return [p / len(self.nets) for p in total]
