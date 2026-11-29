"""`taste serve` runs the service; `taste status` / `taste sync` talk to it.
Agents use the playlist skill's tg.py (similar, search, taste, discover, mix, …),
which asks the service."""

import argparse
import json
import sys
import urllib.request

from .config import HOST, PORT


def ask(path: str, body=None):
    req = urllib.request.Request(f"http://{HOST}:{PORT}{path}", data=None if body is None else json.dumps(body).encode(),
                                 headers={"Content-Type": "application/json"})
    with urllib.request.urlopen(req, timeout=600) as r:
        return json.loads(r.read())


def main() -> None:
    ap = argparse.ArgumentParser(prog="taste")
    sub = ap.add_subparsers(dest="cmd", required=True)
    sub.add_parser("serve", help="run the service (systemd does this)")
    sub.add_parser("status", help="what the service has")
    sub.add_parser("sync", help="ask the service to sync with TubeGrab now")
    b = sub.add_parser("bench", help="what nearest neighbours share, per dial setting and block (kept for comparing)")
    b.add_argument("--sample", type=int, default=1500)
    a = ap.parse_args()
    if a.cmd == "serve":
        from .service import serve
        serve()
        return
    try:
        if a.cmd == "bench":
            out = ask(f"/bench?sample={a.sample}")
            print(out["table"])
            print(f"\n{out['songs']} songs, {out['sample']} sampled · blocks indexed: "
                  + ", ".join(f"{k} {v:.0%}" for k, v in out["coverage"].items()))
            for r in out["earlier"]:
                print(f"earlier {r['at']}: sound=0.5 {r['sound=0.5']}")
            return
        out = ask("/status") if a.cmd == "status" else ask("/sync", {})
    except OSError as e:
        sys.exit(f"taste: the service isn't answering on {HOST}:{PORT} ({e}); systemctl --user status tubegrab-taste")
    print(json.dumps(out, indent=2))


if __name__ == "__main__":
    main()
