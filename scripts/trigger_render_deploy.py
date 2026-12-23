#!/usr/bin/env python3
"""Trigger one exact-commit Render deploy without logging the deploy-hook URL."""

from __future__ import annotations

import os
import re
import sys
from urllib.error import HTTPError, URLError
from urllib.parse import parse_qsl, urlencode, urlsplit, urlunsplit
from urllib.request import Request, urlopen


def hook_url_for_commit(hook_url: str, revision: str) -> str:
    if not re.fullmatch(r"[0-9a-f]{40}", revision):
        raise ValueError("Render deploy revision must be a full lowercase Git SHA")
    parts = urlsplit(hook_url)
    if parts.scheme != "https" or not parts.netloc or parts.username or parts.password or parts.fragment:
        raise ValueError("Render deploy hook must be a secret HTTPS URL")
    query = [(key, value) for key, value in parse_qsl(parts.query, keep_blank_values=True) if key != "ref"]
    query.append(("ref", revision))
    return urlunsplit((parts.scheme, parts.netloc, parts.path, urlencode(query), ""))


def trigger(hook_url: str, revision: str) -> None:
    url = hook_url_for_commit(hook_url, revision)
    try:
        with urlopen(Request(url, method="POST"), timeout=15) as response:
            if not 200 <= response.status < 300:
                raise RuntimeError(f"Render deploy hook returned HTTP {response.status}")
            response.read(64_000)
    except HTTPError as error:
        raise RuntimeError(f"Render deploy hook rejected the request (HTTP {error.code})") from None
    except URLError:
        raise RuntimeError("Render deploy hook request failed; check Render Events before retrying") from None
    print(f"Render accepted an API deployment request for revision {revision}.")


def main() -> int:
    hook_url = os.environ.get("RENDER_DEPLOY_HOOK_URL", "")
    revision = sys.argv[1] if len(sys.argv) == 2 else ""
    try:
        trigger(hook_url, revision)
    except (ValueError, RuntimeError) as error:
        print(f"Render deployment request failed: {error}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
