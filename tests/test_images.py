"""Pictures the helpers save (album covers from the Cover Art Archive): only
real pictures are ever handed to ffmpeg."""
import pytest

from tubegrab import images

HLS_READ_LOCAL_FILE = (b"#EXTM3U\n#EXT-X-MEDIA-SEQUENCE:0\n#EXTINF:10.0,\nfile:///etc/passwd\n#EXT-X-ENDLIST\n")


def test_a_playlist_is_never_given_to_ffmpeg(monkeypatch, tmp_path):
    calls = []
    monkeypatch.setattr(images.subprocess, "run", lambda *a, **k: calls.append(a))

    class Up:
        def save(self, dest):
            open(dest, "wb").write(HLS_READ_LOCAL_FILE)

    assert images._save_picture(Up(), tmp_path / "out.jpg") is False
    assert calls == []


@pytest.mark.parametrize("head, want", [
    (b"\xff\xd8\xff\xe0", "jpeg_pipe"), (b"\x89PNG\r\n\x1a\n....", "png_pipe"), (b"RIFF\x00\x00\x00\x00WEBPVP8 ", "webp_pipe"),
    (b"GIF89a", "gif"), (b"BM\x00\x00", "bmp_pipe"), (b"#EXTM3U", None), (b"ffconcat version 1.0", None), (b"", None),
])
def test_image_demuxer(head, want):
    assert images._image_demuxer(head) == want
