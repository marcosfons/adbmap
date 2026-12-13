# mitmproxy addon: one JSON line per HTTP exchange and per WebSocket message, so adbmap can
# filter traffic without loading mitmproxy's flow files. Credentials are masked before writing.
import json
import os
import time

OUT = os.environ.get("ADBMAP_FLOWS", "flows.jsonl")
SECRET = {"authorization", "cookie", "set-cookie", "proxy-authorization", "x-api-key", "x-csrf-token"}
BODY = 4000


def _headers(h):
    return {k: ("***" if k.lower() in SECRET else v) for k, v in h.items()}


def _text(m):
    if not m.raw_content:
        return ""
    try:
        return (m.get_text(strict=False) or "")[:BODY]
    except Exception:
        return "<%d bytes>" % len(m.raw_content)


def _write(d):
    with open(OUT, "a", encoding="utf-8") as f:
        f.write(json.dumps(d, ensure_ascii=False) + "\n")


def response(flow):
    r, s = flow.request, flow.response
    if flow.websocket is not None:
        return
    end = s.timestamp_end or r.timestamp_start
    _write({"t": r.timestamp_start, "kind": "http", "id": flow.id, "method": r.method, "url": r.pretty_url,
            "status": s.status_code, "req": len(r.raw_content or b""), "resp": len(s.raw_content or b""),
            "ms": round((end - r.timestamp_start) * 1000), "type": s.headers.get("content-type", ""),
            "reqh": _headers(r.headers), "resph": _headers(s.headers), "reqb": _text(r), "respb": _text(s)})


def error(flow):
    _write({"t": time.time(), "kind": "error", "id": flow.id, "url": flow.request.pretty_url, "error": str(flow.error)})


def websocket_start(flow):
    _write({"t": time.time(), "kind": "ws-open", "id": flow.id, "url": flow.request.pretty_url,
            "reqh": _headers(flow.request.headers)})


def websocket_message(flow):
    m = flow.websocket.messages[-1]
    body = m.text[:BODY] if m.is_text else "<%d bytes binary>" % len(m.content)
    _write({"t": m.timestamp, "kind": "ws", "id": flow.id, "url": flow.request.pretty_url,
            "dir": "out" if m.from_client else "in", "len": len(m.content), "body": body})


def websocket_end(flow):
    _write({"t": time.time(), "kind": "ws-close", "id": flow.id, "url": flow.request.pretty_url,
            "code": flow.websocket.close_code})
