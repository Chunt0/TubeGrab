import numpy as np
import pytest

from groove import cache, config, separator

from conftest import run, tone, write_wav


def test_key_is_deterministic_and_covers_settings():
    base = dict(input_sha256="a" * 64, model_hashes={"m": "1"}, versions={"torch": "2"}, settings=separator.Settings().as_dict())
    k = cache.separation_key(**base)
    assert k == cache.separation_key(**{**base, "settings": dict(reversed(list(base["settings"].items())))})
    assert k != cache.separation_key(**{**base, "input_sha256": "b" * 64})
    assert k != cache.separation_key(**{**base, "settings": separator.Settings(device="cpu").as_dict()})
    assert k != cache.separation_key(**{**base, "settings": separator.Settings(overlap=4).as_dict()})
    assert k != cache.separation_key(**{**base, "model_hashes": {"m": "2"}})
    assert k != cache.separation_key(**{**base, "versions": {"torch": "3"}})


def stems_of(x):
    return {s: x * (i + 1) / 10 for i, s in enumerate(config.STEMS)}


def test_round_trip(tmp_path):
    c = cache.StemCache(tmp_path)
    stems = stems_of(tone(0.5))
    c.store("k1", stems, {"a": 1})
    got = c.load("k1")
    assert all(np.array_equal(got[s], stems[s]) for s in config.STEMS)
    assert not [p for p in tmp_path.iterdir() if p.name.startswith(".k1")]


@pytest.mark.parametrize("damage", ["missing_stem", "truncated", "manifest", "wrong_key"])
def test_damaged_entries_are_misses(tmp_path, damage):
    c = cache.StemCache(tmp_path)
    c.store("k1", stems_of(tone(0.5)), {})
    d = tmp_path / "k1"
    if damage == "missing_stem":
        (d / "piano.wav").unlink()
    elif damage == "truncated":
        data = (d / "bass.wav").read_bytes()
        (d / "bass.wav").write_bytes(data[: len(data) // 2])
    elif damage == "manifest":
        (d / "manifest.json").write_text("{")
    else:
        (d / "manifest.json").write_text((d / "manifest.json").read_text().replace('"k1"', '"k2"'))
    assert c.load("k1") is None


def test_repeat_requests_reuse_the_separation(capsys, tmp_path, fake_backend):
    src = write_wav(tmp_path / "song.wav", tone())
    code, r = run(capsys, "separate", src, "--keep", "drums")
    assert (code, r["cache_hit"], fake_backend.calls) == (0, False, 1)
    for argv in (["--keep", "bass"], ["--remove", "vocals", "--format", "flac"], ["--keep", "drums", "--codec", "alac", "--overwrite"],
                 ["--keep", "piano", "--format", "mp3", "--bitrate", "128"], ["--split", "--output-dir", tmp_path / "s"]):
        code, r = run(capsys, "separate", src, *argv)
        assert (code, r["cache_hit"]) == (0, True), r
    assert fake_backend.calls == 1


def test_new_content_or_settings_separate_again(capsys, tmp_path, fake_backend, monkeypatch):
    src = write_wav(tmp_path / "song.wav", tone())
    run(capsys, "separate", src, "--keep", "drums")
    write_wav(src, tone(peak=0.3))  # same name, new content
    code, r = run(capsys, "separate", src, "--keep", "drums", "--overwrite")
    assert r["cache_hit"] is False and fake_backend.calls == 2
    code, r = run(capsys, "separate", src, "--keep", "drums", "--overwrite", "--device", "cpu")
    assert r["cache_hit"] is False and fake_backend.calls == 3


def test_no_cache_neither_reads_nor_writes(capsys, tmp_path, fake_backend, isolated_cache):
    src = write_wav(tmp_path / "song.wav", tone())
    code, r = run(capsys, "separate", src, "--keep", "drums", "--no-cache")
    assert r["cache_hit"] is False and not (isolated_cache / "stems").exists()
    run(capsys, "separate", src, "--keep", "bass")  # fills the cache
    code, r = run(capsys, "separate", src, "--keep", "guitar", "--no-cache")
    assert r["cache_hit"] is False and fake_backend.calls == 3


def test_clear_keeps_model_weights(capsys, tmp_path, fake_backend, isolated_cache):
    models = isolated_cache / "models"
    models.mkdir(parents=True)
    (models / "weights.ckpt").write_bytes(b"w")
    run(capsys, "separate", write_wav(tmp_path / "song.wav", tone()), "--keep", "drums")
    code, r = run(capsys, "cache", "info")
    assert r["separations"] == 1 and r["stems_bytes"] > 0
    code, r = run(capsys, "cache", "clear", "--scope", "all", "--yes")
    assert code == 0 and r["bytes_freed"] > 0
    assert (models / "weights.ckpt").exists() and not (isolated_cache / "stems").exists()
    code, r = run(capsys, "cache", "info")
    assert r["separations"] == 0
