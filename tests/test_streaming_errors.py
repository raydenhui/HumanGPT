"""Integration: streaming error paths and tool calls on the Responses stream.

A streaming request can end without an answer (discard, timeout, shutdown). Before the
first frame the client gets the same HTTP error as a non-streaming call. After frames
were sent the status is already 200, so the error goes out as an SSE frame in the
shape the OpenAI API uses.
"""

from __future__ import annotations

import asyncio
import json

import httpx
import openai
import pytest
from conftest import chat_frames, find_pending_row, parked_post, push_word, responses_events

CHAT = {"model": "human-gpt", "messages": [{"role": "user", "content": "hi"}], "stream": True}
RESP = {
    "model": "human-gpt",
    "input": "What is the weather in Paris?",
    "stream": True,
    "tools": [{"type": "function", "name": "get_weather", "parameters": {"type": "object"}}],
}


# --------------------------------------------------------------- before any frame


@pytest.mark.parametrize(
    ("endpoint", "body"),
    [("/v1/chat/completions", CHAT), ("/v1/responses", RESP)],
)
async def test_stream_discarded_before_first_frame_returns_503(client, state, endpoint, body):
    task = await parked_post(client, endpoint, body)
    row = await find_pending_row(state, endpoint=endpoint)
    assert (await client.post(f"/api/requests/{row.id}/discard")).status_code == 200

    resp = await task
    assert resp.status_code == 503
    assert resp.json()["error"]["code"] == "request_discarded"


async def test_stream_timed_out_before_first_frame_returns_504(client, state):
    task = await parked_post(client, "/v1/chat/completions", CHAT)
    row = await find_pending_row(state)
    assert (await client.post(f"/api/requests/{row.id}/timeout")).status_code == 200

    resp = await task
    assert resp.status_code == 504
    assert resp.json()["error"]["code"] == "request_timeout"


async def test_stream_interrupted_by_shutdown_returns_503(settings):
    from humangpt.app import create_app

    app = create_app(settings=settings)
    state = app.state.app_state
    transport = httpx.ASGITransport(app=app)
    async with httpx.AsyncClient(transport=transport, base_url="http://test", timeout=10) as client:
        async with app.router.lifespan_context(app):
            task = await parked_post(client, "/v1/chat/completions", CHAT)
            await find_pending_row(state)
        resp = await asyncio.wait_for(task, timeout=5)

    assert resp.status_code == 503
    assert resp.json()["error"]["code"] == "server_interrupted"


# --------------------------------------------------------------- after frames were sent


async def test_chat_stream_discarded_mid_stream_sends_error_frame(client, state):
    task = await parked_post(client, "/v1/chat/completions", CHAT)
    row = await find_pending_row(state)
    await push_word(client, row.id, "Hello")
    assert (await client.post(f"/api/requests/{row.id}/discard")).status_code == 200

    resp = await task
    assert resp.status_code == 200
    frames = chat_frames(resp.text)
    assert json.loads(frames[0])["choices"][0]["delta"]["content"] == "Hello"
    error = json.loads(frames[-1])["error"]
    assert error["code"] == "request_discarded"
    assert error["type"] == "api_connection_error"
    assert "[DONE]" not in frames


async def test_responses_stream_timed_out_mid_stream_sends_error_event(client, state):
    task = await parked_post(client, "/v1/responses", RESP)
    row = await find_pending_row(state, endpoint="/v1/responses")
    await push_word(client, row.id, "Sunny")
    assert (await client.post(f"/api/requests/{row.id}/timeout")).status_code == 200

    resp = await task
    assert resp.status_code == 200
    events = responses_events(resp.text)
    names = [name for name, _ in events]
    assert names[:5] == [
        "response.created",
        "response.in_progress",
        "response.output_item.added",
        "response.content_part.added",
        "response.output_text.delta",
    ]
    name, payload = events[-1]
    assert name == "error"
    assert payload["type"] == "error"
    assert payload["code"] == "request_timeout"
    assert "response.completed" not in names


async def test_sdk_raises_on_chat_error_frame(client, state):
    sdk = openai.AsyncOpenAI(
        api_key="sk-test",
        base_url="http://test/v1",
        max_retries=0,
        http_client=httpx.AsyncClient(transport=client._transport, base_url="http://test", timeout=30),
    )
    task = asyncio.create_task(
        sdk.chat.completions.create(model="human-gpt", messages=CHAT["messages"], stream=True)
    )
    row = await find_pending_row(state)
    await push_word(client, row.id, "Partial")
    await client.post(f"/api/requests/{row.id}/discard")

    stream = await task
    received = []
    with pytest.raises(openai.APIError, match="discarded"):
        async for chunk in stream:
            received.append(chunk.choices[0].delta.content)
    assert received == ["Partial"]
