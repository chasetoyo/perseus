#!/usr/bin/env python3
"""
Import RaceRender-format telemetry CSVs through POST /api/v1/sessions/import.

This is a thin client for exercising the endpoint the companion app uses: it
signs in, uploads each file, and prints what the server decided — which track
the session was filed under, whether a track or layout was created, and any
warnings about the file. All parsing and matching happens server-side.

Usage:
    python scripts/import_racerender.py FILE [FILE ...] \\
        --email driver@example.com \\
        [--password secret123 | $IMPORT_PASSWORD] \\
        [--api-url http://localhost:8080] \\
        [--dry-run] \\
        [--session-type circuit] \\
        [--track-config-id <uuid>] \\
        [--vehicle-id <uuid|null>] \\
        [--track-name NAME] [--layout-name NAME] \\
        [--raw]

--dry-run reports what an import would do (matched layout, new track, ...)
without writing anything. Re-importing a file is safe: the server recognises
the same bytes and returns the first session.

--raw sends the CSV as a text/csv body instead of multipart/form-data. It
streams from disk rather than building the form in memory.

Exit status is 0 when every file imported, 1 when any failed.
"""

import argparse
import os
import sys

import requests

TIMEOUT_S = 300  # a large file is parsed and stored before the response


def login(api_url: str, email: str, password: str) -> str:
    resp = requests.post(
        f"{api_url}/api/v1/auth/login",
        json={"username": email, "password": password},
        timeout=10,
    )
    if resp.status_code != 200:
        sys.exit(f"[ERROR] Login failed ({resp.status_code}): {resp.text}")
    return resp.json()["access_token"]


def import_file(api_url: str, token: str, path: str, params: dict, raw: bool) -> requests.Response:
    url = f"{api_url}/api/v1/sessions/import"
    headers = {"Authorization": f"Bearer {token}"}
    name = os.path.basename(path)
    with open(path, "rb") as fh:
        if raw:
            params = {**params, "filename": name}
            return requests.post(
                url,
                params=params,
                data=fh,
                headers={**headers, "Content-Type": "text/csv"},
                timeout=TIMEOUT_S,
            )
        return requests.post(
            url,
            params=params,
            files={"file": (name, fh, "text/csv")},
            headers=headers,
            timeout=TIMEOUT_S,
        )


def describe(name: str, status: int, body: dict) -> None:
    rec = body["recording"]
    track = body["track"]
    verb = {
        "provided": "filed under the layout you named",
        "matched": "matched an existing layout",
        "new_layout": "added a new private layout to a known track",
        "new_track": "created a new private track",
        "none": "stored with no track",
    }[track["outcome"]]

    flags = []
    if body["dry_run"]:
        flags.append("DRY RUN")
    if body["already_imported"]:
        flags.append("ALREADY IMPORTED")
    print(f"\n{name}  [{status}] {' '.join(flags)}".rstrip())
    print(
        f"  recording : {rec['samples']:,} samples, {rec['laps']} laps, "
        f"{rec['duration_s'] / 60:.1f} min, speed in {rec['speed_unit'] or 'n/a'}, "
        f"time from {rec['time_source']}, {rec['skipped_rows']} rows skipped"
    )
    if rec.get("source"):
        print(f"  source    : {rec['source']}")
    print(f"  track     : {verb}")
    if track.get("track_name"):
        print(f"              {track['track_name']} / {track.get('track_config_name', '?')}")
    if track.get("start_line_distance_m") is not None:
        extra = ""
        if track.get("length_error_pct") is not None:
            extra = f", lap length within {track['length_error_pct']:.1f}%"
        print(f"              finish point {track['start_line_distance_m']:.0f} m from its start line{extra}")
    if track["outcome"] in ("new_layout", "new_track"):
        print(f"              ({track['candidates']} catalog layouts considered)")
    if body.get("session"):
        print(f"  session   : {body['session']['id']}")
    for w in body.get("warnings") or []:
        print(f"  warning   : {w}")


def main() -> None:
    p = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    p.add_argument("files", nargs="+")
    p.add_argument("--api-url", default="http://localhost:8080")
    p.add_argument("--email", required=True)
    p.add_argument("--password", default=os.environ.get("IMPORT_PASSWORD"))
    p.add_argument("--dry-run", action="store_true")
    p.add_argument("--session-type", default=None)
    p.add_argument("--track-config-id", default=None)
    p.add_argument("--vehicle-id", default=None)
    p.add_argument("--track-name", default=None)
    p.add_argument("--layout-name", default=None)
    p.add_argument("--raw", action="store_true")
    args = p.parse_args()

    if not args.password:
        sys.exit("[ERROR] Pass --password or set IMPORT_PASSWORD.")

    api_url = args.api_url.rstrip("/")
    token = login(api_url, args.email, args.password)

    params = {
        k: v
        for k, v in {
            "session_type": args.session_type,
            "track_config_id": args.track_config_id,
            "vehicle_id": args.vehicle_id,
            "track_name": args.track_name,
            "layout_name": args.layout_name,
            "dry_run": "true" if args.dry_run else None,
        }.items()
        if v is not None
    }

    failed = 0
    for path in args.files:
        name = os.path.basename(path)
        try:
            resp = import_file(api_url, token, path, params, args.raw)
        except (OSError, requests.RequestException) as exc:
            print(f"\n{name}  [ERROR] {exc}", file=sys.stderr)
            failed += 1
            continue
        if resp.status_code not in (200, 201):
            print(f"\n{name}  [ERROR {resp.status_code}] {resp.text}", file=sys.stderr)
            failed += 1
            continue
        describe(name, resp.status_code, resp.json())

    sys.exit(1 if failed else 0)


if __name__ == "__main__":
    main()
