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
WORKERS = int(os.environ.get("TASTE_WORKERS", max(1, min(20, len(os.sched_getaffinity(0)) - 2))))

# the vector spaces kept for every song, and how much each counts in "sounds like"
SPACES = {"clap": 0.4, "mert": 0.4, "effnet": 0.2}

DATA.mkdir(parents=True, exist_ok=True)
