"""The engine's gain handling and stem checks, against a stand-in for audio-separator
that behaves like 0.49.1's separate_numpy (including its per-stem normalization)."""

import numpy as np
import pytest

from groove import config, separator
from groove.output import GrooveError

from conftest import SHARES, tone


class Backend:
    """Splits the mix into fixed shares, then, like the real library, scales any
    stem whose peak exceeds the threshold (1.0) down to exactly 1.0."""

    def __init__(self, shares=SHARES, labels=None, frames_delta=0, boost=None):
        self.shares, self.labels, self.frames_delta, self.boost = shares, labels, frames_delta, boost or {}
        self.inputs = []

    def separate_numpy(self, audio, rate):
        assert rate == config.SAMPLE_RATE
        self.inputs.append(audio.copy())
        if np.abs(audio).max() > 1.0:
            audio = audio / np.abs(audio).max()
        out = {}
        for name, share in self.shares.items():
            stem = audio * share * self.boost.get(name, 1.0)
            if self.frames_delta:
                stem = stem[: len(stem) + self.frames_delta]
            top = np.abs(stem).max()
            out[(self.labels or {}).get(name, name)] = (stem / top if top > 1.0 else stem).astype(np.float32)
        return out


def engine(backend):
    return separator.Engine(backend, separator.Settings())


def test_loud_input_comes_back_at_its_own_level():
    x = tone(peak=1.23)  # AAC decodes often peak above 1.0
    b = Backend()
    stems = engine(b).separate(x)
    assert np.abs(b.inputs[0]).max() == pytest.approx(separator.HEADROOM_PEAK)
    for name, share in SHARES.items():
        assert np.allclose(stems[name], x * share, atol=1e-6)
    assert np.allclose(sum(stems.values()), x, atol=1e-5)


def test_quiet_input_is_not_amplified():
    x = tone(peak=0.2)
    b = Backend()
    engine(b).separate(x)
    assert np.array_equal(b.inputs[0], x)


def test_a_normalized_stem_is_detected_and_retried():
    x = tone(peak=0.5)
    b = Backend(shares={**SHARES, "bass": 1.0}, boost={"bass": 2.5})  # bass peaks at 1.25: normalized
    stems = engine(b).separate(x)
    assert len(b.inputs) == 2  # the first pass hit the backend's normalization
    assert np.allclose(stems["bass"], x * 2.5, atol=1e-5)


def test_gives_up_if_normalization_persists():
    class Always(Backend):
        def separate_numpy(self, audio, rate):
            out = super().separate_numpy(audio, rate)
            out["drums"] = out["drums"] / np.abs(out["drums"]).max()
            return out

    with pytest.raises(GrooveError) as e:
        engine(Always()).separate(tone())
    assert e.value.code == "GAIN_NOT_PRESERVED"


def test_labels_are_normalized_to_canonical_order():
    stems = engine(Backend(labels={s: s.upper() for s in SHARES})).separate(tone())
    assert list(stems) == list(config.STEMS)


def test_missing_stem_is_invalid():
    shares = {k: v for k, v in SHARES.items() if k != "piano"}
    with pytest.raises(GrooveError) as e:
        engine(Backend(shares=shares)).separate(tone())
    assert e.value.code == "INVALID_STEMS"


def test_misaligned_stems_are_invalid():
    with pytest.raises(GrooveError) as e:
        engine(Backend(frames_delta=-10)).separate(tone())
    assert e.value.code == "INVALID_STEMS"


def test_out_of_memory_is_reported_not_downgraded():
    class OutOfMemoryError(RuntimeError):
        pass

    class Oom(Backend):
        def separate_numpy(self, audio, rate):
            raise OutOfMemoryError("CUDA out of memory")

    with pytest.raises(GrooveError) as e:
        engine(Oom()).separate(tone())
    assert e.value.code == "GPU_OUT_OF_MEMORY" and e.value.exit_code == 5
