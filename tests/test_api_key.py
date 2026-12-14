"""Integration: the optional static API key guards /v1 only, never the operator UI."""

from __future__ import annotations

from dataclasses import replace

import httpx
import pytest_asyncio

from humangpt.app import create_app

KEY = "sk-humangpt-test"


@pytest_asyncio.fixture
async def keyed_client(settings):
    app = create_app(settings=replace(settings, openai_api_key=KEY))
    async with app.router.lifespan_context(app):
        transport = httpx.ASGITransport(app=app)
        async with httpx.AsyncClient(transport=transport, base_url="http://test", timeout=10) as client:
            yield client


async def test_missing_key_is_rejected_with_openai_error(keyed_client):
    resp = await keyed_client.get("/v1/models")
    assert resp.status_code == 401
    assert resp.headers["www-authenticate"] == "Bearer"
    err = resp.json()["error"]
    assert err["code"] == "invalid_api_key"
    assert err["type"] == "invalid_request_error"


async def test_wrong_key_is_rejected(keyed_client):
    resp = await keyed_client.get("/v1/models", headers={"Authorization": "Bearer sk-wrong"})
    assert resp.status_code == 401


async def test_non_bearer_scheme_is_rejected(keyed_client):
    resp = await keyed_client.get("/v1/models", headers={"Authorization": f"Basic {KEY}"})
    assert resp.status_code == 401


async def test_correct_key_is_accepted(keyed_client):
    resp = await keyed_client.get("/v1/models", headers={"Authorization": f"Bearer {KEY}"})
    assert resp.status_code == 200
    assert resp.json()["object"] == "list"


async def test_rejected_post_never_reaches_the_queue(keyed_client):
    resp = await keyed_client.post(
        "/v1/chat/completions",
        json={"model": "human-gpt", "messages": [{"role": "user", "content": "hi"}]},
    )
    assert resp.status_code == 401
    queue = await keyed_client.get("/api/requests")
    assert queue.json()["pending"] == []


async def test_operator_ui_and_api_need_no_key(keyed_client):
    assert (await keyed_client.get("/")).status_code == 200
    assert (await keyed_client.get("/api/meta")).status_code == 200
    assert (await keyed_client.get("/api/settings")).status_code == 200


async def test_any_key_mode_accepts_requests_without_a_header(client):
    resp = await client.get("/v1/models")
    assert resp.status_code == 200
