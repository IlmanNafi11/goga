#!/usr/bin/env python3
"""Stub Google OAuth/OIDC server for the verification harness.

Stands in for the Google OAuth boundary (ADR-7): JWKS (`/jwks`) and token
exchange (`/token`). The authorize redirect is not called by Goga (it only
builds the Location header), so the harness reads state/nonce from the 302.

The authorization code encodes the user and the nonce:
  ok.<nonce>       -> admin@example.com (allowlisted, sub stub-sub-admin)
  denied.<nonce>  -> stranger@example.com (NOT allowlisted, sub stub-sub-stranger)
The ID token is RS256-signed with a throwaway key generated via openssl.
Usage: stub-google.py <port> <client_id> <client_secret>
"""
import base64
import json
import os
import subprocess
import sys
import tempfile
from http.server import BaseHTTPRequestHandler, HTTPServer
from urllib.parse import parse_qs

PORT = int(sys.argv[1])
CLIENT_ID = sys.argv[2]
CLIENT_SECRET = sys.argv[3]
KID = "stub-google-1"

_TMP = tempfile.mkdtemp(prefix="goga-stub-google-")
_KEY = os.path.join(_TMP, "google.pem")
subprocess.run(["openssl", "genrsa", "-out", _KEY, "2048"], check=True, capture_output=True)
_MODHEX = subprocess.run(
    ["openssl", "rsa", "-in", _KEY, "-noout", "-modulus"],
    check=True, capture_output=True, text=True,
).stdout.strip().split("=", 1)[1]


def b64u(data: bytes) -> str:
    return base64.urlsafe_b64encode(data).decode("ascii").rstrip("=")


def sign(message: bytes) -> bytes:
    path = os.path.join(_TMP, "msg")
    with open(path, "wb") as f:
        f.write(message)
    return subprocess.run(
        ["openssl", "dgst", "-sha256", "-sign", _KEY, path],
        check=True, capture_output=True,
    ).stdout


def id_token(sub: str, email: str, nonce: str) -> str:
    import time
    header = {"alg": "RS256", "typ": "JWT", "kid": KID}
    now = int(time.time())
    payload = {
        "iss": "https://accounts.google.com",
        "aud": CLIENT_ID,
        "azp": CLIENT_ID,
        "sub": sub,
        "email": email,
        "email_verified": True,
        "nonce": nonce,
        "iat": now,
        "exp": now + 3600,
    }
    signing = b64u(json.dumps(header).encode()) + "." + b64u(json.dumps(payload).encode())
    sig = sign(signing.encode())
    return signing + "." + b64u(sig)


class Handler(BaseHTTPRequestHandler):
    def _json(self, status: int, obj) -> None:
        body = json.dumps(obj).encode()
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_GET(self):
        if self.path == "/jwks":
            n = bytes.fromhex(_MODHEX)
            self._json(200, {"keys": [{
                "kty": "RSA", "alg": "RS256", "use": "sig", "kid": KID,
                "n": b64u(n), "e": b64u((65537).to_bytes(3, "big")),
            }]})
            return
        self._json(404, {"error": "not_found"})

    def do_POST(self):
        if self.path != "/token":
            self._json(404, {"error": "not_found"})
            return
        length = int(self.headers.get("Content-Length") or 0)
        form = parse_qs(self.rfile.read(length).decode("utf-8"))
        get = lambda k: (form.get(k) or [""])[0]
        if get("client_id") != CLIENT_ID or get("client_secret") != CLIENT_SECRET \
                or get("grant_type") != "authorization_code" or not get("code_verifier"):
            self._json(401, {"error": "invalid_client"})
            return
        code = get("code")
        kind, _, nonce = code.partition(".")
        if kind == "ok":
            sub, email = "stub-sub-admin", "admin@example.com"
        elif kind == "denied":
            sub, email = "stub-sub-stranger", "stranger@example.com"
        else:
            self._json(400, {"error": "invalid_grant"})
            return
        self._json(200, {
            "access_token": "stub-access-token",
            "token_type": "Bearer",
            "expires_in": 3600,
            "id_token": id_token(sub, email, nonce),
        })

    def log_message(self, *args):
        pass


HTTPServer(("127.0.0.1", PORT), Handler).serve_forever()
