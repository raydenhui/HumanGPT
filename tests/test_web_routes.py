"""Integration: SPA shell routes and the /events live-update stream."""

from __future__ import annotations

import asyncio
from dataclasses import replace

import pytest

from humangpt.web.routes import events

SPA_PATHS = [
    "/",
    "/requests/req_abc",
    "/history",
    "/history/req_abc",
    "/templates",
    "/settings",
]


@pytest.mark.parametrize("path", SPA_PATHS)
async def test_every_spa_route_serves_the_shell(client, path):
    resp = await client.get(path)
    assert resp.status_code == 200
    assert resp.headers["content-type"].startswith("text/html")
    # A rebuilt bundle has new asset names, so the shell must never be cached.
    assert "no-cache" in resp.headers["cache-control"]
    assert '<div id="root">' in resp.text


async def test_spa_shell_references_assets_that_exist(client):
    """The committed build must ship every asset its index.html points at."""
    import re

    html = (await client.get("/")).text
    assets = re.findall(r'(?:src|href)="(/static/dist/assets/[^"]+)"', html)
    assert assets, "index.html references no built assets"
    for asset in assets:
        resp = await client.get(asset)
        assert resp.status_code == 200, asset


async def test_events_stream_sends_connected_then_updates(state):
    resp = await events(request=None, state=state)
    assert resp.media_type == "text/event-stream"
    stream = resp.body_iterator
    try:
        first = await asyncio.wait_for(stream.__anext__(), timeout=1)
        assert first.startswith("event: connected\n")

        state.hub.publish({"type": "request-changed", "id": "req_live", "state": "pending"})
        update = await asyncio.wait_for(stream.__anext__(), timeout=1)
        assert update.startswith("event: update\n")
        assert '"id":"req_live"' in update.replace(" ", "")
    finally:
        await stream.aclose()


async def test_events_stream_unsubscribes_when_the_browser_leaves(state):
    resp = await events(request=None, state=state)
    stream = resp.body_iterator
    await asyncio.wait_for(stream.__anext__(), timeout=1)
    assert len(state.hub._listeners) == 1
    await stream.aclose()
    assert state.hub._listeners == {}


async def test_events_stream_sends_keepalive_when_idle(state, monkeypatch):
    # The route clamps keepalive to at least 1 s; shrink the wait instead of sleeping.
    monkeypatch.setattr(state, "settings", replace(state.settings, ui_sse_keepalive_s=1))
    real_wait_for = asyncio.wait_for

    async def fast_wait_for(aw, timeout):
        return await real_wait_for(aw, timeout=min(timeout, 0.05))

    monkeypatch.setattr("humangpt.web.routes.asyncio.wait_for", fast_wait_for)
    resp = await events(request=None, state=state)
    stream = resp.body_iterator
    try:
        await stream.__anext__()  # connected
        keepalive = await real_wait_for(stream.__anext__(), timeout=1)
        assert keepalive == ": keepalive\n\n"
    finally:
        await stream.aclose()
