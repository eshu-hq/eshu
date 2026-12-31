#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
"""Stateful fake `gh` for scripts/tests/test-release-draft-publish.py.

Models only the calls the release scripts make, against a JSON state file named
by FAKE_GH_STATE. Published releases are immutable: any asset change fails with
the HTTP 422 GitHub returns (eshu#12715). Unknown calls exit 99.
"""

import base64
import json
import os
import re
import sys

UPLOAD = "https://uploads.github.com/repos/o/r/releases/{}/assets{{?name,label}}"


class GhError(Exception):
    """A failed fake API call."""


def add_asset(state: dict, release: dict, name: str, data: bytes) -> None:
    """Append an uploaded asset to a release."""
    if any(a["name"] == name for a in release["assets"]):
        raise GhError("HTTP 422: already_exists")
    state["next_id"] += 1
    release["assets"].append(
        {
            "id": state["next_id"],
            "name": name,
            "state": "uploaded",
            "data": base64.b64encode(data).decode(),
        }
    )


def mutable(release: dict) -> dict:
    """Return the release, or fail if it is published."""
    if not release["draft"]:
        raise GhError("HTTP 422: Cannot upload assets to an immutable release.")
    return release


def public(release: dict) -> dict:
    """Return the API view of a release (asset bytes omitted)."""
    out = {k: v for k, v in release.items() if k != "assets"}
    out["upload_url"] = UPLOAD.format(release["id"])
    out["assets"] = [
        {k: v for k, v in a.items() if k != "data"} for a in release["assets"]
    ]
    return out


def release_by_id(state: dict, release_id: int) -> dict:
    """Find a release by numeric id."""
    for release in state["releases"]:
        if release["id"] == release_id:
            return release
    raise GhError("HTTP 404: Not Found")


def asset_by_id(state: dict, asset_id: int) -> tuple[dict, dict]:
    """Find an asset and its release by numeric asset id."""
    for release in state["releases"]:
        for asset in release["assets"]:
            if asset["id"] == asset_id:
                return release, asset
    raise GhError("HTTP 404: Not Found")


def list_releases(state: dict, paginate: bool) -> None:
    """Emit the release list, one array per page like `gh api --paginate`."""
    state["list_calls"] += 1
    if state.get("fail_lists", 0) >= state["list_calls"]:
        raise GhError("HTTP 502: Bad Gateway")
    for pending in state.get("appear", []):
        if pending["after"] == state["list_calls"]:
            release = release_by_id(state, pending["release"])
            for name, text in pending["assets"].items():
                add_asset(state, release, name, text.encode())
    pages = [[public(r)] for r in state["releases"]] or [[]]
    if not paginate:
        pages = pages[:1]
    sys.stdout.write("".join(json.dumps(page) for page in pages))


def api(state: dict, argv: list[str]) -> None:
    """Handle `gh api`."""
    method, path, source, paginate, accept, fields = "GET", "", "", False, "", {}
    args = iter(argv)
    for arg in args:
        if arg == "-X":
            method = next(args)
        elif arg == "-H":
            header = next(args)
            if header.lower().startswith("accept:"):
                accept = header.split(":", 1)[1].strip()
        elif arg in ("-f", "-F"):
            key, value = next(args).split("=", 1)
            typed = arg == "-F" and value in ("true", "false")
            fields[key] = value == "true" if typed else value
        elif arg == "--input":
            source = next(args)
        elif arg == "--paginate":
            paginate = True
        else:
            path = arg

    upload = re.fullmatch(
        r"https://uploads\.github\.com/repos/o/r/releases/(\d+)/assets\?name=(.+)",
        path,
    )
    path = path.lstrip("/").split("?")[0] if not upload else path
    asset = re.fullmatch(r"repos/o/r/releases/assets/(\d+)", path)
    release = re.fullmatch(r"repos/o/r/releases/(\d+)", path)

    if upload and method == "POST":
        name = upload.group(2)
        target = mutable(release_by_id(state, int(upload.group(1))))
        if name not in state.get("drop_uploads", []):
            with open(source, "rb") as handle:
                add_asset(state, target, name, handle.read())
        print("{}")
    elif asset and method == "DELETE":
        target, found = asset_by_id(state, int(asset.group(1)))
        mutable(target)["assets"].remove(found)
    elif asset and method == "GET":
        if accept != "application/octet-stream":
            raise GhError("asset download needs Accept: application/octet-stream")
        target, found = asset_by_id(state, int(asset.group(1)))
        sys.stdout.buffer.write(base64.b64decode(found["data"]))
        if found["name"] == state.get("replace_after_download"):
            target["assets"].remove(found)
            add_asset(state, target, found["name"], b"replaced")
    elif release and method == "GET":
        print(json.dumps(public(release_by_id(state, int(release.group(1))))))
    elif release and method == "PATCH":
        target = release_by_id(state, int(release.group(1)))
        target.update(fields)
        print(json.dumps(public(target)))
    elif path == "repos/o/r/releases" and method == "GET":
        list_releases(state, paginate)
    else:
        raise SystemExit(99)


def create(state: dict, argv: list[str]) -> None:
    """Handle `gh release create`."""
    tag = argv[0]
    state["next_id"] += 1
    state["releases"].append(
        {
            "id": state["next_id"],
            "tag_name": tag,
            "draft": "--draft" in argv,
            "prerelease": "--prerelease" in argv,
            "assets": [],
        }
    )
    print(f"https://github.com/o/r/releases/tag/untagged-{state['next_id']}")


def main(argv: list[str]) -> int:
    """Run one fake gh invocation and persist the state."""
    path = os.environ["FAKE_GH_STATE"]
    with open(path, encoding="utf-8") as handle:
        state = json.load(handle)
    state["log"].append(argv)
    status = 0
    try:
        if argv[:1] == ["api"]:
            api(state, argv[1:])
        elif argv[:2] == ["release", "create"]:
            create(state, argv[2:])
        else:
            status = 99
    except GhError as err:
        print(f"gh: {err}", file=sys.stderr)
        status = 1
    with open(path, "w", encoding="utf-8") as handle:
        json.dump(state, handle)
    return status


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
