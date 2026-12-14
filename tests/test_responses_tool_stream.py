"""Integration: tool-call answers on streaming requests.

A Responses stream answered with a tool call emits function_call events, not
output_text events. A once-mode tool call must not push an empty text delta.
"""

from __future__ import annotations

import asyncio
import json

import httpx
import openai
from conftest import answer_via_web, chat_frames, find_pending_row, parked_post, push_word, responses_events

CHAT = {"model": "human-gpt", "messages": [{"role": "user", "content": "hi"}], "stream": True}
RESP = {
    "model": "human-gpt",
    "input": "What is the weather in Paris?",
    "stream": True,
    "tools": [{"type": "function", "name": "get_weather", "parameters": {"type": "object"}}],
}


async def test_responses_stream_tool_call(client, state):
    task = await parked_post(client, "/v1/responses", RESP)
    row = await find_pending_row(state, endpoint="/v1/responses")
    answer = await answer_via_web(
        client,
        row.id,
        text="",
        is_tool_call=True,
        tool_name="get_weather",
        tool_arguments='{"city": "Paris"}',
        stream_mode="once",
    )
    assert answer.status_code == 200

    resp = await task
    assert resp.status_code == 200
    events = responses_events(resp.text)
    assert [name for name, _ in events] == [
        "response.created",
        "response.in_progress",
        "response.output_item.added",
        "response.function_call_arguments.delta",
        "response.function_call_arguments.done",
        "response.output_item.done",
        "response.completed",
    ]
    by_name = dict(events)
    added = by_name["response.output_item.added"]["item"]
    assert added["type"] == "function_call"
    assert added["name"] == "get_weather"
    assert added["arguments"] == ""
    assert by_name["response.function_call_arguments.delta"]["delta"] == '{"city": "Paris"}'
    assert by_name["response.function_call_arguments.done"]["arguments"] == '{"city": "Paris"}'
    done = by_name["response.output_item.done"]["item"]
    assert done["id"] == added["id"] == by_name["response.function_call_arguments.delta"]["item_id"]
    assert done["call_id"] == added["call_id"]
    output = by_name["response.completed"]["response"]["output"]
    assert output[0]["type"] == "function_call"
    assert output[0]["arguments"] == '{"city": "Paris"}'


async def test_responses_stream_tool_call_after_live_words(client, state):
    """Words typed before the operator flags a tool call close out as a message item."""
    task = await parked_post(client, "/v1/responses", RESP)
    row = await find_pending_row(state, endpoint="/v1/responses")
    await push_word(client, row.id, "Checking")
    await answer_via_web(
        client,
        row.id,
        text="Checking",
        is_tool_call=True,
        tool_name="get_weather",
        tool_arguments='{"city": "Paris"}',
        stream_mode="word-chunk",
    )

    resp = await task
    events = responses_events(resp.text)
    names = [name for name, _ in events]
    assert names == [
        "response.created",
        "response.in_progress",
        "response.output_item.added",
        "response.content_part.added",
        "response.output_text.delta",
        "response.output_text.done",
        "response.content_part.done",
        "response.output_item.done",
        "response.output_item.added",
        "response.function_call_arguments.delta",
        "response.function_call_arguments.done",
        "response.output_item.done",
        "response.completed",
    ]
    by_index = [(name, p.get("output_index")) for name, p in events if "output_index" in p]
    assert ("response.output_text.done", 0) in by_index
    assert ("response.function_call_arguments.done", 1) in by_index
    assert events[5][1]["text"] == "Checking"


async def test_sdk_reads_responses_tool_call_stream(client, state):
    sdk = openai.AsyncOpenAI(
        api_key="sk-test",
        base_url="http://test/v1",
        max_retries=0,
        http_client=httpx.AsyncClient(transport=client._transport, base_url="http://test", timeout=30),
    )
    task = asyncio.create_task(
        sdk.responses.create(
            model="human-gpt",
            input=RESP["input"],
            tools=RESP["tools"],
            stream=True,
            extra_body={"stream_mode": "once"},
        )
    )
    row = await find_pending_row(state, endpoint="/v1/responses")
    await answer_via_web(
        client, row.id, is_tool_call=True, tool_name="get_weather", tool_arguments='{"city":"Paris"}'
    )

    stream = await task
    types = []
    final = None
    async for event in stream:
        types.append(event.type)
        if event.type == "response.completed":
            final = event.response
    assert "response.function_call_arguments.done" in types
    assert final is not None
    call = final.output[0]
    assert call.type == "function_call"
    assert call.name == "get_weather"
    assert json.loads(call.arguments) == {"city": "Paris"}


async def test_once_mode_tool_call_sends_no_empty_text_delta(client, state):
    """A tool-call answer has no text, so once mode must not push an empty text delta."""
    task = await parked_post(client, "/v1/chat/completions", {**CHAT, "stream_mode": "once"})
    row = await find_pending_row(state)
    await answer_via_web(
        client, row.id, text="", is_tool_call=True, tool_name="search", tool_arguments="{}", stream_mode="once"
    )
    resp = await task
    frames = [json.loads(f) for f in chat_frames(resp.text) if f != "[DONE]"]
    contents = [f["choices"][0]["delta"].get("content") for f in frames if f.get("choices")]
    assert "" not in contents
    assert frames[0]["choices"][0]["delta"]["tool_calls"][0]["function"]["name"] == "search"
