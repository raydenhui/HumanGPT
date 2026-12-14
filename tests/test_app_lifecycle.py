"""Integration: app lifecycle. Shutdown and the signal hook release parked clients."""

from __future__ import annotations

import asyncio
import signal

import httpx
import pytest
from conftest import find_pending_row

from humangpt.app import assert_single_worker, create_app

CHAT = {"model": "human-gpt", "messages": [{"role": "user", "content": "still there?"}]}


async def _wait_for(predicate, timeout: float = 2.0) -> None:
    deadline = asyncio.get_running_loop().time() + timeout
    while asyncio.get_running_loop().time() < deadline:
        if predicate():
            return
        await asyncio.sleep(0.01)
    raise AssertionError("condition never became true")


def test_single_worker_check_passes_by_default(monkeypatch):
    monkeypatch.delenv("WEB_CONCURRENCY", raising=False)
    assert_single_worker()
    monkeypatch.setenv("WEB_CONCURRENCY", "1")
    assert_single_worker()


def test_single_worker_check_rejects_many_workers(monkeypatch):
    monkeypatch.setenv("WEB_CONCURRENCY", "2")
    with pytest.raises(SystemExit, match="single uvicorn worker"):
        assert_single_worker()


async def test_shutdown_releases_parked_client_with_503(settings):
    app = create_app(settings=settings)
    state = app.state.app_state
    transport = httpx.ASGITransport(app=app)
    async with httpx.AsyncClient(transport=transport, base_url="http://test", timeout=10) as client:
        async with app.router.lifespan_context(app):
            task = asyncio.create_task(client.post("/v1/chat/completions", json=CHAT))
            row = await find_pending_row(state)
        # Lifespan exit interrupts every parked request before closing the DB.
        resp = await asyncio.wait_for(task, timeout=5)

    assert resp.status_code == 503
    assert resp.json()["error"]["code"] == "server_interrupted"
    assert row.id.startswith("req_")


async def test_shutdown_marks_rows_interrupted(settings):
    app = create_app(settings=settings)
    state = app.state.app_state
    transport = httpx.ASGITransport(app=app)
    async with httpx.AsyncClient(transport=transport, base_url="http://test", timeout=10) as client:
        async with app.router.lifespan_context(app):
            task = asyncio.create_task(client.post("/v1/chat/completions", json=CHAT))
            row = await find_pending_row(state)
        await asyncio.wait_for(task, timeout=5)

    # The lifespan closed the DB; reopen it to check the row.
    from humangpt.db import Database

    db = Database(settings.db_path)
    try:
        fresh = db.get_request(row.id)
        assert fresh.state == "interrupted"
        assert fresh.interrupted_at is not None
    finally:
        db.close()


async def test_signal_hook_interrupts_parked_requests_and_chains_old_handler(settings):
    seen: list[int] = []
    original = signal.getsignal(signal.SIGTERM)
    signal.signal(signal.SIGTERM, lambda signum, frame: seen.append(signum))
    try:
        app = create_app(settings=settings, install_signal_hook=True)
        state = app.state.app_state
        transport = httpx.ASGITransport(app=app)
        async with httpx.AsyncClient(transport=transport, base_url="http://test", timeout=10) as client:
            async with app.router.lifespan_context(app):
                hook = signal.getsignal(signal.SIGTERM)
                assert callable(hook) and hook is not original

                task = asyncio.create_task(client.post("/v1/chat/completions", json=CHAT))
                row = await find_pending_row(state)

                # Call the hook the way the interpreter would on SIGTERM.
                hook(signal.SIGTERM, None)
                resp = await asyncio.wait_for(task, timeout=5)

                assert resp.status_code == 503
                assert resp.json()["error"]["code"] == "server_interrupted"
                assert state.db.get_request(row.id).state == "interrupted"
                # uvicorn's own handler must still run so shutdown proceeds.
                assert seen == [signal.SIGTERM]

            # Lifespan exit puts the previous handler back.
            restored = signal.getsignal(signal.SIGTERM)
            assert restored is not hook
    finally:
        signal.signal(signal.SIGTERM, original)


async def test_signal_hook_is_off_unless_asked(settings):
    before = signal.getsignal(signal.SIGTERM)
    app = create_app(settings=settings)
    async with app.router.lifespan_context(app):
        assert signal.getsignal(signal.SIGTERM) is before


async def test_timeout_sweep_publishes_release_to_ui(app, client, state):
    """The lifespan wires queue releases into the hub, so the UI hears about timeouts."""
    import time

    listener_id, events = state.hub.subscribe()
    try:
        task = asyncio.create_task(client.post("/v1/chat/completions", json=CHAT))
        row = await find_pending_row(state)

        # Run the sweep as if the deadline had passed, instead of sleeping.
        released = state.queue.sweep_expired(now=time.time() + 3600)
        assert released == [row.id]

        resp = await asyncio.wait_for(task, timeout=5)
        assert resp.status_code == 504
        assert resp.json()["error"]["code"] == "request_timeout"

        seen = []
        while not events.empty():
            seen.append(events.get_nowait())
        assert {"type": "request-changed", "id": row.id, "state": "pending"} in seen
        assert {"type": "request-changed", "id": row.id, "state": "timed_out"} in seen
    finally:
        state.hub.unsubscribe(listener_id)
