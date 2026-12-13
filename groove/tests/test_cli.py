import json
import os
import subprocess
import sys

import numpy as np
import pytest

from groove import audio, cli, config
from groove.commands.separate import output_names

from conftest import SHARES, rms, run, to_format, tone, write_wav


# --- the result contract ---------------------------------------------------------

def test_argument_error_is_one_json_object_with_null_command(capsys):
    code, r = run(capsys, "--bogus")
    assert code == 2
    assert r == {"schema_version": 1, "command": None, "status": "error", "code": "INVALID_ARGUMENTS", "message": r["message"]}


def test_subcommand_argument_error_names_the_command(capsys, song):
    code, r = run(capsys, "separate", song, "--keep", "drums", "--remove", "bass")
    assert (code, r["command"], r["code"]) == (2, "separate", "INVALID_ARGUMENTS")


def test_management_commands_name_themselves(capsys):
    code, r = run(capsys, "cache", "clear", "--scope", "stems")
    assert (code, r["command"], r["code"]) == (2, "cache clear", "CONFIRMATION_REQUIRED")


def test_help_and_version_are_plain():
    for args in (["--help"], ["--version"], ["separate", "--help"]):
        r = subprocess.run([sys.executable, "-m", "groove.cli", *args], capture_output=True, text=True)
        assert r.returncode == 0 and not r.stdout.startswith("{")
    help_text = subprocess.run([sys.executable, "-m", "groove.cli", "separate", "--help"], capture_output=True, text=True).stdout
    for stem in config.STEMS:
        assert stem in help_text
    assert "examples:" in help_text


def test_analysis_commands_refuse_separation_options(capsys, song):
    code, r = run(capsys, "analyze", song, "--keep", "drums")
    assert (code, r["code"], r["command"]) == (2, "INVALID_ARGUMENTS", "analyze")


# --- stem selection --------------------------------------------------------------

@pytest.mark.parametrize("argv, code", [
    (["--keep", "drums,banjo"], "UNKNOWN_STEM"),
    (["--keep", "drums,DRUMS"], "DUPLICATE_STEM"),
    (["--keep", " , "], "EMPTY_SELECTION"),
    (["--keep", "drums,"], "EMPTY_SELECTION"),
    (["--remove", "drums,bass,guitar,vocals,piano,other"], "REMOVES_ALL"),
    ([], "NO_SELECTION"),
])
def test_bad_selections(capsys, song, fake_backend, argv, code):
    exit_code, r = run(capsys, "separate", song, *argv)
    assert (exit_code, r["code"]) == (2, code)
    assert fake_backend.calls == 0  # validated before any inference


def test_selection_is_case_and_space_insensitive_and_canonical(capsys, song, fake_backend):
    code, r = run(capsys, "separate", song, "--keep", " Bass , DRUMS ")
    assert code == 0
    assert r["stems"] == ["drums", "bass"]
    assert r["outputs"] == [str(song.parent / "song.drums+bass.m4a")]


def test_default_names():
    assert output_names("song", ["drums"], None, False, "m4a") == ["song.drums.m4a"]
    assert output_names("song", ["drums", "bass"], None, False, "m4a") == ["song.drums+bass.m4a"]
    assert output_names("song", ["drums", "guitar", "vocals", "piano", "other"], ["bass"], False, "m4a") == ["song.no-bass.m4a"]
    assert output_names("song", ["drums", "guitar", "piano", "other"], ["bass", "vocals"], False, "flac") == ["song.no-bass+vocals.flac"]
    assert output_names("song", ["drums", "bass"], None, True, "wav") == ["song.drums.wav", "song.bass.wav"]


# --- formats, codecs and bitrates ------------------------------------------------

@pytest.mark.parametrize("argv, code", [
    (["-o", "{d}/x.ogg"], "UNSUPPORTED_OUTPUT_FORMAT"),
    (["-o", "{d}/x"], "UNSUPPORTED_OUTPUT_FORMAT"),
    (["-o", "{d}/x.wav", "--format", "flac"], "FORMAT_CONFLICT"),
    (["--format", "flac", "--codec", "alac"], "CODEC_NOT_APPLICABLE"),
    (["--codec", "alac", "--bitrate", "256"], "BITRATE_NOT_APPLICABLE"),
    (["--format", "wav", "--bitrate", "256"], "BITRATE_NOT_APPLICABLE"),
    (["--format", "mp3", "--bitrate", "100"], "INVALID_BITRATE"),
    (["--bitrate", "48"], "INVALID_BITRATE"),
    (["--bitrate", "400"], "INVALID_BITRATE"),
    (["--split", "-o", "{d}/x.m4a"], "INVALID_ARGUMENTS"),
    (["-o", "{d}/x.m4a", "--output-dir", "{d}"], "INVALID_ARGUMENTS"),
    (["--bitrate", "high"], "INVALID_ARGUMENTS"),
])
def test_bad_output_options(capsys, song, fake_backend, argv, code):
    argv = [a.format(d=song.parent) for a in argv]
    exit_code, r = run(capsys, "separate", song, "--keep", "drums", *argv)
    assert (exit_code, r["code"]) == (2, code)
    assert fake_backend.calls == 0


def probe(path):
    return audio.probe(path)


@pytest.mark.parametrize("argv, fmt, codec, bitrate, bits", [
    ([], "m4a", "aac", 320, None),
    (["--codec", "alac"], "m4a", "alac", None, 24),
    (["--format", "flac"], "flac", "flac", None, 24),
    (["--format", "wav"], "wav", "pcm_s24le", None, None),
    (["--format", "mp3"], "mp3", "mp3", 320, None),
    (["--format", "mp3", "--bitrate", "192"], "mp3", "mp3", 192, None),
    (["--bitrate", "100"], "m4a", "aac", 100, None),
])
def test_every_format_is_written_and_verified(capsys, song, fake_backend, argv, fmt, codec, bitrate, bits):
    code, r = run(capsys, "separate", song, "--keep", "drums,bass", *argv)
    assert code == 0, r
    assert (r["format"], r["codec"], r["bitrate_kbps"]) == (fmt, codec, bitrate)
    out = r["outputs"][0]
    assert out.endswith(f".{fmt}")
    info = probe(out)
    assert info["codec"] == codec and info["sample_rate"] == 44100 and info["channels"] == 2
    if bits:
        assert info["bits_per_raw_sample"] == bits
    assert abs(info["duration"] - 2.0) < 0.15


def test_format_inferred_from_output_path(capsys, song, fake_backend, tmp_path):
    code, r = run(capsys, "separate", song, "--keep", "drums,bass", "-o", tmp_path / "practice" / "take.WAV")
    assert code == 0
    assert (r["format"], r["codec"], r["bitrate_kbps"]) == ("wav", "pcm_s24le", None)
    assert r["outputs"] == [str(tmp_path / "practice" / "take.WAV")]


def test_split_with_explicit_format(capsys, song, fake_backend, tmp_path):
    code, r = run(capsys, "separate", song, "--split", "--format", "flac", "--output-dir", tmp_path / "stems")
    assert code == 0
    assert r["mode"] == "split" and r["stems"] == list(config.STEMS)
    assert r["outputs"] == [str(tmp_path / "stems" / f"song.{s}.flac") for s in config.STEMS]
    assert all(probe(p)["codec"] == "flac" for p in r["outputs"])


# --- levels ----------------------------------------------------------------------

def test_mix_keeps_relative_levels(capsys, song, fake_backend, tmp_path):
    x = audio.decode(song)
    code, r = run(capsys, "separate", song, "--keep", "drums,bass", "--format", "wav", "--output-dir", tmp_path)
    assert code == 0 and r["attenuation_db"] == 0.0
    y = audio.decode(r["outputs"][0])
    assert np.allclose(y, x * (SHARES["drums"] + SHARES["bass"]), atol=1e-5)


def test_remove_sums_the_kept_stems(capsys, song, fake_backend, tmp_path):
    x = audio.decode(song)
    code, r = run(capsys, "separate", song, "--remove", "bass", "--format", "wav", "--output-dir", tmp_path)
    assert r["stems"] == ["drums", "guitar", "vocals", "piano", "other"]
    assert np.allclose(audio.decode(r["outputs"][0]), x * (1 - SHARES["bass"]), atol=1e-5)


def test_keep_three_stems_exactly(capsys, song, fake_backend, tmp_path):
    x = audio.decode(song)
    code, r = run(capsys, "separate", song, "--keep", "drums,guitar,vocals", "--format", "wav", "--output-dir", tmp_path)
    want = SHARES["drums"] + SHARES["guitar"] + SHARES["vocals"]
    assert np.allclose(audio.decode(r["outputs"][0]), x * want, atol=1e-5)


def test_loud_mix_gets_one_uniform_attenuation(capsys, tmp_path, fake_backend):
    loud = write_wav(tmp_path / "loud.wav", tone(peak=1.4))
    x = audio.decode(loud)
    code, r = run(capsys, "separate", loud, "--remove", "piano", "--format", "wav", "--output-dir", tmp_path)
    y = audio.decode(r["outputs"][0])
    assert audio.peak(y) <= 10 ** (-1 / 20) + 1e-4
    ratio = y / np.where(np.abs(x) > 1e-3, x, np.nan)
    assert np.nanstd(ratio) < 1e-3  # the same gain on every sample
    assert r["attenuation_db"] > 0


def test_split_stems_share_one_attenuation(capsys, tmp_path, fake_backend):
    loud = write_wav(tmp_path / "loud.wav", tone(peak=4.0))  # drums alone (0.3) peaks at 1.2
    code, r = run(capsys, "separate", loud, "--keep", "drums,bass", "--split", "--format", "wav", "--output-dir", tmp_path)
    drums, bass = (audio.decode(p) for p in r["outputs"])
    assert audio.peak(drums) <= 10 ** (-1 / 20) + 1e-4
    assert rms(drums) / rms(bass) == pytest.approx(SHARES["drums"] / SHARES["bass"], rel=1e-3)


def test_lossy_output_does_not_clip(capsys, tmp_path, fake_backend):
    loud = write_wav(tmp_path / "loud.wav", tone(peak=2.0))
    code, r = run(capsys, "separate", loud, "--keep", "drums,bass,guitar,vocals,piano,other", "--format", "mp3", "--output-dir", tmp_path)
    assert code == 0
    assert audio.peak(audio.decode(r["outputs"][0])) < config.CLIP_LEVEL


# --- inputs ----------------------------------------------------------------------

@pytest.mark.parametrize("codec_args", [["-c:a", "aac", "-b:a", "256k"], ["-c:a", "alac"]])
def test_aac_and_alac_m4a_inputs(capsys, tmp_path, fake_backend, codec_args):
    src = to_format(write_wav(tmp_path / "s.wav", tone()), tmp_path / "in.m4a", *codec_args)
    code, r = run(capsys, "separate", src, "--keep", "bass", "--output-dir", tmp_path / "o")
    assert code == 0 and probe(r["outputs"][0])["codec"] == "aac"


def test_mono_is_duplicated(capsys, tmp_path, fake_backend):
    mono = write_wav(tmp_path / "mono.wav", tone()[:, 0])
    x = audio.decode(mono)
    assert x.shape[1] == 2 and np.array_equal(x[:, 0], x[:, 1])
    assert np.allclose(x[:, 0], tone()[:, 0], atol=1e-6)  # no level change from upmixing


def test_multichannel_is_refused(capsys, tmp_path, fake_backend):
    six = write_wav(tmp_path / "six.wav", np.tile(tone(), (1, 3)))
    code, r = run(capsys, "separate", six, "--keep", "drums")
    assert (code, r["code"]) == (3, "UNSUPPORTED_CHANNELS")


def test_missing_and_bad_input(capsys, tmp_path, fake_backend):
    code, r = run(capsys, "separate", tmp_path / "nope.m4a", "--keep", "drums")
    assert (code, r["code"]) == (3, "INPUT_NOT_FOUND")
    junk = tmp_path / "junk.m4a"
    junk.write_bytes(b"not audio at all")
    code, r = run(capsys, "separate", junk, "--keep", "drums")
    assert (code, r["code"]) == (3, "UNSUPPORTED_INPUT")
    assert not list(tmp_path.glob("junk.*.m4a"))


def test_awkward_filenames(capsys, tmp_path, fake_backend):
    name = "my song $(touch pwned) `id` ; 'quotes' & ü日本.wav"
    src = write_wav(tmp_path / name, tone())
    code, r = run(capsys, "separate", src, "--keep", "drums", "--output-dir", tmp_path / "out dir")
    assert code == 0
    assert os.path.exists(r["outputs"][0]) and r["outputs"][0].endswith("ü日本.drums.m4a")
    assert not (tmp_path / "pwned").exists() and not os.path.exists("pwned")


# --- protecting files ------------------------------------------------------------

def test_existing_output_is_refused_then_overwritten(capsys, song, fake_backend):
    dest = song.parent / "song.drums.m4a"
    dest.write_bytes(b"keep me")
    code, r = run(capsys, "separate", song, "--keep", "drums")
    assert (code, r["code"]) == (6, "OUTPUT_EXISTS")
    assert dest.read_bytes() == b"keep me" and fake_backend.calls == 0
    code, r = run(capsys, "separate", song, "--keep", "drums", "--overwrite")
    assert code == 0 and probe(dest)["codec"] == "aac"


def test_existing_split_file_blocks_the_whole_run(capsys, song, fake_backend):
    (song.parent / "song.bass.m4a").write_bytes(b"x")
    code, r = run(capsys, "separate", song, "--keep", "drums,bass", "--split")
    assert (code, r["code"]) == (6, "OUTPUT_EXISTS")
    assert not (song.parent / "song.drums.m4a").exists()


def test_input_is_never_overwritten(capsys, song, fake_backend, tmp_path):
    original = song.read_bytes()
    code, r = run(capsys, "separate", song, "--keep", "drums", "-o", song, "--overwrite")
    assert (code, r["code"]) == (6, "OUTPUT_IS_INPUT")
    link = tmp_path / "link.wav"
    link.symlink_to(song)
    code, r = run(capsys, "separate", song, "--keep", "drums", "-o", link, "--overwrite")
    assert (code, r["code"]) == (6, "OUTPUT_IS_INPUT")
    assert song.read_bytes() == original


def test_outputs_are_ordinary_files(capsys, song, fake_backend):
    old = os.umask(0o002)
    try:
        code, r = run(capsys, "separate", song, "--keep", "drums")
    finally:
        os.umask(old)
    assert oct(os.stat(r["outputs"][0]).st_mode & 0o777) == oct(0o664)
    assert not [p for p in song.parent.iterdir() if ".tmp." in p.name]


def test_failure_leaves_no_files(capsys, song, monkeypatch, fake_backend):
    def broken(*a, **k):
        raise audio.GrooveError("OUTPUT_INVALID", "boom", 6)

    monkeypatch.setattr(audio, "validate", broken)
    code, r = run(capsys, "separate", song, "--keep", "drums,bass", "--split")
    assert (code, r["code"]) == (6, "OUTPUT_INVALID") and "outputs" not in r
    assert sorted(p.name for p in song.parent.iterdir() if p.name != "cache") == ["song.wav"]


# --- the device ------------------------------------------------------------------

def test_no_cuda_fails_instead_of_falling_back(capsys, song, monkeypatch):
    import torch

    monkeypatch.setattr(torch.cuda, "is_available", lambda: False)
    code, r = run(capsys, "separate", song, "--keep", "drums")
    assert (code, r["code"]) == (4, "CUDA_UNAVAILABLE")
    assert r["message"] == "CUDA is unavailable; install a compatible PyTorch CUDA build."


def test_human_mode_prints_only_paths(capsys, song, fake_backend):
    assert cli.main(["separate", str(song), "--keep", "drums,bass", "--split"]) == 0
    out = capsys.readouterr().out.splitlines()
    assert out == [str(song.parent / "song.drums.m4a"), str(song.parent / "song.bass.m4a")]
