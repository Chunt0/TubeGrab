"""Where things are. Everything can be moved with an environment variable."""

import os
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
SERVER = os.environ.get("TUBEGRAB_URL", "http://192.168.254.10:8765").rstrip("/")
DATA = Path(os.environ.get("TASTE_DATA", Path.home() / ".local/share/tubegrab-taste"))
DB = DATA / "taste.db"
MODELS = Path(os.environ.get("TASTE_MODELS", ROOT / "models"))
HOST, PORT = "127.0.0.1", int(os.environ.get("TASTE_PORT", "8766"))

# larger_clap_music's text side is broken (every description embeds to nearly the same
# vector, in transformers 4 and 5 alike); music_and_speech is the same family and works
CLAP_MODEL = "laion/larger_clap_music_and_speech"
CLAP_REVISION = "195c3a3e68faebb3e2088b9a79e79b43ddbda76b"
MERT_MODEL = "m-a-p/MERT-v1-330M"
MERT_REVISION = "5240c2708a5acaee1007f43fb9735c7dcd0b78c9"   # remote code read and pinned

WINDOW_S = 10                 # each song is heard as a few 10 s windows spread over it
MAX_DECODE_S = 20 * 60        # long mixes: only the first 20 minutes
CPUS = len(os.sched_getaffinity(0))


def workers(gpu: bool) -> int:
    """Processes for decoding, Essentia and the measurements. With a GPU they can have
    nearly every core; without one, CLAP and MERT run on the CPU and need most of them."""
    if os.environ.get("TASTE_WORKERS"):
        return int(os.environ["TASTE_WORKERS"])
    return max(1, min(20, CPUS - 2)) if gpu else max(2, CPUS // 4)


def torch_threads(gpu: bool) -> int:
    """CPU threads for the models: a few with a GPU (more would only spin against the
    workers), the cores the workers leave free without one."""
    return 4 if gpu else max(4, CPUS - workers(False))

# The blocks kept for every song, and how much each counts in "sounds like". Two
# profiles, mixed by the `sound` dial (0..1, default SOUND): STYLE leans on what the
# music is (CLAP and EffNet learned from descriptions and genre tags; MERT's high
# layers), SOUND on what it sounds like (MERT's low layers and their texture, and
# measured rhythm, timbre and arc, see sonic.py).
STYLE = {"clap": 0.35, "effnet": 0.35, "mert_hi": 0.2, "mert_lo": 0.1}
SOUND = {"mert_lo": 0.25, "mert_tex": 0.15, "rhythm": 0.25, "timbre": 0.2, "arc": 0.05, "clap": 0.1}
SOUND_DEFAULT = 0.5
SPACES = tuple(dict.fromkeys([*STYLE, *SOUND]))      # every block, once
MEASURED = ("rhythm", "timbre", "arc")              # raw measurements: standardised before comparing


def weights(sound: float = SOUND_DEFAULT) -> dict[str, float]:
    sound = min(1.0, max(0.0, float(sound)))
    return {s: (1 - sound) * STYLE.get(s, 0) + sound * SOUND.get(s, 0) for s in SPACES}

DATA.mkdir(parents=True, exist_ok=True)
