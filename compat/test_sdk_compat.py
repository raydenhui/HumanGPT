"""The official openai Python SDK reads everything the Go server sends."""

from __future__ import annotations

import asyncio
import base64
import json

import httpx
import openai
import pytest

WEATHER_TOOL = {
    "type": "function",
    "function": {
        "name": "get_weather",
        "description": "Current weather for a city",
        "parameters": {
            "type": "object",
            "properties": {"city": {"type": "string"}},
            "required": ["city"],
        },
    },
}


async def test_models(sdk):
    models = await sdk.models.list()
    assert [m.id for m in models.data] == ["human-gpt"]
    model = await sdk.models.retrieve("human-gpt")
    assert model.owned_by == "humangpt"
    with pytest.raises(openai.NotFoundError):
        await sdk.models.retrieve("missing")


async def test_chat(sdk, operator):
    task = asyncio.create_task(
        sdk.chat.completions.create(
            model="human-gpt",
            messages=[{"role": "system", "content": "Poetry only."}, {"role": "user", "content": "Say hello."}],
        )
    )
    row = await operator.pending()
    assert row["snippet"] == "Say hello."
    await operator.answer(row["id"], text="Hello, brave tester!", operator="qa")

    completion = await task
    assert completion.object == "chat.completion"
    assert completion.choices[0].message.content == "Hello, brave tester!"
    assert completion.choices[0].finish_reason == "stop"
    assert completion.usage.total_tokens == completion.usage.prompt_tokens + completion.usage.completion_tokens


async def test_chat_stream_live_words(sdk, operator):
    task = asyncio.create_task(
        sdk.chat.completions.create(
            model="human-gpt",
            messages=[{"role": "user", "content": "Count to three."}],
            stream=True,
            stream_options={"include_usage": True},
        )
    )
    row = await operator.pending()
    for word in ["One,", " two,"]:
        await operator.delta(row["id"], word)
    await operator.answer(row["id"], text="One, two, three!")

    stream = await task
    pieces, finish, usage = [], [], None
    async for chunk in stream:
        if chunk.usage:
            usage = chunk.usage
        if chunk.choices and chunk.choices[0].delta.content:
            pieces.append(chunk.choices[0].delta.content)
        if chunk.choices and chunk.choices[0].finish_reason:
            finish.append(chunk.choices[0].finish_reason)
    assert pieces == ["One,", " two,", " three!"]
    assert finish == ["stop"]
    assert usage is not None and usage.completion_tokens > 0


async def test_chat_tool_calls(sdk, operator):
    task = asyncio.create_task(
        sdk.chat.completions.create(
            model="human-gpt",
            messages=[{"role": "user", "content": "Weather in Berlin and Paris?"}],
            tools=[WEATHER_TOOL],
        )
    )
    row = await operator.pending()
    assert row["tools"] == ["get_weather"]
    await operator.answer(
        row["id"],
        tool_calls=[
            {"name": "get_weather", "arguments": {"city": "Berlin"}},
            {"name": "get_weather", "arguments": '{"city": "Paris"}'},
        ],
    )

    completion = await task
    calls = completion.choices[0].message.tool_calls
    assert completion.choices[0].finish_reason == "tool_calls"
    assert [json.loads(c.function.arguments)["city"] for c in calls] == ["Berlin", "Paris"]
    assert all(c.id.startswith("call_") for c in calls)


async def test_chat_stream_tool_calls(sdk, operator):
    task = asyncio.create_task(
        sdk.chat.completions.create(
            model="human-gpt", messages=[{"role": "user", "content": "x"}], tools=[WEATHER_TOOL], stream=True
        )
    )
    row = await operator.pending()
    await operator.answer(row["id"], tool_calls=[{"name": "get_weather", "arguments": {"city": "Rome"}}])

    stream = await task
    args, names, finish = "", [], None
    async for chunk in stream:
        choice = chunk.choices[0]
        for call in choice.delta.tool_calls or []:
            if call.function.name:
                names.append(call.function.name)
            args += call.function.arguments or ""
        finish = choice.finish_reason or finish
    assert names == ["get_weather"]
    assert json.loads(args) == {"city": "Rome"}
    assert finish == "tool_calls"


async def test_chat_stream_parallel_tool_calls(sdk, operator):
    task = asyncio.create_task(
        sdk.chat.completions.create(
            model="human-gpt",
            messages=[{"role": "user", "content": "Rome and Oslo?"}],
            tools=[WEATHER_TOOL],
            stream=True,
        )
    )
    row = await operator.pending()
    await operator.answer(
        row["id"],
        tool_calls=[
            {"name": "get_weather", "arguments": {"city": "Rome"}},
            {"name": "get_weather", "arguments": {"city": "Oslo"}},
        ],
    )

    stream = await task
    by_index: dict[int, dict[str, str]] = {}
    finish = None
    async for chunk in stream:
        choice = chunk.choices[0]
        for call in choice.delta.tool_calls or []:
            slot = by_index.setdefault(call.index, {"id": "", "name": "", "args": ""})
            if call.id:
                slot["id"] = call.id
            if call.function.name:
                slot["name"] = call.function.name
            slot["args"] += call.function.arguments or ""
        finish = choice.finish_reason or finish

    assert finish == "tool_calls"
    assert len(by_index) == 2
    assert all(by_index[i]["id"].startswith("call_") and by_index[i]["name"] == "get_weather" for i in (0, 1))
    assert [json.loads(by_index[i]["args"])["city"] for i in (0, 1)] == ["Rome", "Oslo"]


async def test_chat_stream_helper_accumulates(sdk, operator):
    """The SDK's higher-level stream helper builds the final message."""

    async def consume():
        async with sdk.chat.completions.stream(
            model="human-gpt", messages=[{"role": "user", "content": "hi"}]
        ) as stream:
            async for _ in stream:
                pass
            return await stream.get_final_completion()

    task = asyncio.create_task(consume())
    row = await operator.pending()
    await operator.delta(row["id"], "Hi")
    await operator.answer(row["id"], text="Hi there")
    final = await task
    assert final.choices[0].message.content == "Hi there"


async def test_responses(sdk, operator):
    task = asyncio.create_task(
        sdk.responses.create(model="human-gpt", instructions="Be terse.", input="What color is the ocean?")
    )
    row = await operator.pending("/v1/responses")
    await operator.answer(row["id"], text="Blue, mostly.")

    resp = await task
    assert resp.object == "response"
    assert resp.status == "completed"
    assert resp.output_text == "Blue, mostly."
    assert resp.usage.total_tokens == resp.usage.input_tokens + resp.usage.output_tokens


async def test_responses_stream(sdk, operator):
    task = asyncio.create_task(sdk.responses.create(model="human-gpt", input="tell me", stream=True))
    row = await operator.pending("/v1/responses")
    await operator.delta(row["id"], "The answer")
    await operator.answer(row["id"], text="The answer is 42.")

    stream = await task
    types, deltas, final = [], [], None
    async for event in stream:
        types.append(event.type)
        if event.type == "response.output_text.delta":
            deltas.append(event.delta)
        if event.type == "response.completed":
            final = event.response
    assert types[:2] == ["response.created", "response.in_progress"]
    assert types[-1] == "response.completed"
    assert "".join(deltas) == "The answer is 42."
    assert final.output_text == "The answer is 42."


async def test_responses_stream_tool_call(sdk, operator):
    task = asyncio.create_task(
        sdk.responses.create(
            model="human-gpt",
            input="weather?",
            stream=True,
            tools=[{"type": "function", "name": "get_weather", "parameters": {"type": "object"}}],
        )
    )
    row = await operator.pending("/v1/responses")
    await operator.answer(row["id"], tool_calls=[{"name": "get_weather", "arguments": {"city": "Oslo"}}])

    stream = await task
    final = None
    types = []
    async for event in stream:
        types.append(event.type)
        if event.type == "response.completed":
            final = event.response
    assert "response.function_call_arguments.done" in types
    call = final.output[0]
    assert call.type == "function_call" and call.name == "get_weather"
    assert json.loads(call.arguments) == {"city": "Oslo"}


async def test_responses_stream_parallel_tool_calls(sdk, operator):
    task = asyncio.create_task(
        sdk.responses.create(
            model="human-gpt",
            input="weather in Oslo and book flight",
            stream=True,
            tools=[
                {"type": "function", "name": "get_weather", "parameters": {"type": "object"}},
                {"type": "function", "name": "book_flight", "parameters": {"type": "object"}},
            ],
        )
    )
    row = await operator.pending("/v1/responses")
    await operator.answer(
        row["id"],
        tool_calls=[
            {"name": "get_weather", "arguments": {"city": "Oslo"}},
            {"name": "book_flight", "arguments": {"to": "Tokyo"}},
        ],
    )

    stream = await task
    final = None
    async for event in stream:
        if event.type == "response.completed":
            final = event.response
    assert final is not None and len(final.output) == 2
    assert [c.name for c in final.output] == ["get_weather", "book_flight"]
    assert json.loads(final.output[0].arguments) == {"city": "Oslo"}
    assert json.loads(final.output[1].arguments) == {"to": "Tokyo"}


async def test_responses_stream_helper(sdk, operator):
    async def consume():
        async with sdk.responses.stream(model="human-gpt", input="hi") as stream:
            async for _ in stream:
                pass
            return await stream.get_final_response()

    task = asyncio.create_task(consume())
    row = await operator.pending("/v1/responses")
    await operator.answer(row["id"], text="Hello from a human")
    final = await task
    assert final.output_text == "Hello from a human"


async def test_vision_inputs_are_shown_to_the_operator(sdk, operator):
    data_uri = "data:image/png;base64," + base64.b64encode(b"\x89PNG fake").decode()
    task = asyncio.create_task(
        sdk.chat.completions.create(
            model="human-gpt",
            messages=[
                {
                    "role": "user",
                    "content": [
                        {"type": "text", "text": "What is in these?"},
                        {"type": "image_url", "image_url": {"url": data_uri}},
                        {"type": "image_url", "image_url": {"url": "https://example.com/cat.png"}},
                    ],
                }
            ],
        )
    )
    row = await operator.pending()
    assert row["images"] == 2
    detail = (await operator.client.get(f"/requests/{row['id']}")).json()
    assert detail["summary"]["messages"][0]["images"] == [data_uri, "https://example.com/cat.png"]
    await operator.answer(row["id"], text="A cat and a PNG.")
    completion = await task
    assert completion.usage.prompt_tokens >= 765 + 85


@pytest.mark.parametrize(
    ("action", "error"),
    [("discard", openai.InternalServerError), ("timeout", openai.APIStatusError)],
)
async def test_release_before_answer_raises(sdk, operator, action, error):
    task = asyncio.create_task(
        sdk.chat.completions.create(model="human-gpt", messages=[{"role": "user", "content": "x"}])
    )
    row = await operator.pending()
    await operator.action(row["id"], action)
    with pytest.raises(error) as exc:
        await task
    assert exc.value.status_code in {503, 504}


async def test_discard_mid_stream_raises_api_error(sdk, operator):
    task = asyncio.create_task(
        sdk.chat.completions.create(model="human-gpt", messages=[{"role": "user", "content": "x"}], stream=True)
    )
    row = await operator.pending()
    await operator.delta(row["id"], "Partial")
    stream = await task
    received = []

    async def read():
        async for chunk in stream:
            received.append(chunk.choices[0].delta.content)

    reader = asyncio.create_task(read())
    while not received:
        await asyncio.sleep(0.01)
    await operator.action(row["id"], "discard")
    with pytest.raises(openai.APIError, match="discarded"):
        await reader
    assert received == ["Partial"]


async def test_bad_request_is_openai_error(sdk):
    with pytest.raises(openai.BadRequestError) as exc:
        await sdk.chat.completions.create(model="human-gpt", messages="not a list")  # type: ignore[arg-type]
    assert exc.value.code == "invalid_request"


class TestAPIKey:
    @pytest.fixture
    def server_env(self):
        return {"OPENAI_API_KEY": "sk-right"}

    async def test_wrong_key(self, server):
        client = openai.AsyncOpenAI(api_key="sk-wrong", base_url=server.base_url + "/v1", max_retries=0)
        with pytest.raises(openai.AuthenticationError):
            await client.models.list()

    async def test_right_key(self, server):
        client = openai.AsyncOpenAI(api_key="sk-right", base_url=server.base_url + "/v1", max_retries=0)
        assert (await client.models.list()).data


async def test_sigterm_releases_parked_client(server, sdk):
    task = asyncio.create_task(
        sdk.chat.completions.create(model="human-gpt", messages=[{"role": "user", "content": "x"}])
    )
    async with httpx.AsyncClient(base_url=server.base_url) as client:
        for _ in range(200):
            if (await client.get("/api/meta")).json()["pending"] == 1:
                break
            await asyncio.sleep(0.01)
    server.proc.terminate()
    with pytest.raises(openai.InternalServerError) as exc:
        await task
    assert exc.value.code == "server_interrupted"
    assert server.proc.wait(timeout=5) == 0


async def test_embeddings_float_and_base64(sdk):
    r1 = await sdk.embeddings.create(model="human-gpt", input=["a", "b"], dimensions=16)
    r2 = await sdk.embeddings.create(model="human-gpt", input=["a", "b"], dimensions=16)
    assert len(r1.data) == 2
    assert len(r1.data[0].embedding) == 16
    assert r1.data[0].embedding == r2.data[0].embedding
    assert r1.data[0].embedding != r1.data[1].embedding

    r64 = await sdk.embeddings.create(
        model="human-gpt",
        input="a",
        dimensions=16,
        encoding_format="base64",
    )
    assert isinstance(r64.data[0].embedding, str)
    assert len(base64.b64decode(r64.data[0].embedding)) == 16 * 4


async def test_completions_and_stream(sdk, operator):
    task = asyncio.create_task(sdk.completions.create(model="human-gpt", prompt="Hello:"))
    row = await operator.pending("/v1/completions")
    await operator.answer(row["id"], text=" world")
    res = await task
    assert res.object == "text_completion"
    assert res.choices[0].text == " world"

    stream_task = asyncio.create_task(
        sdk.completions.create(
            model="human-gpt",
            prompt="Stream:",
            stream=True,
            stream_options={"include_usage": True},
        )
    )
    row_s = await operator.pending("/v1/completions")
    await operator.answer(row_s["id"], text="one two")
    stream = await stream_task
    pieces = []
    async for chunk in stream:
        if chunk.choices and chunk.choices[0].text:
            pieces.append(chunk.choices[0].text)
    assert "".join(pieces) == "one two"


async def test_injected_429_rate_limit(sdk, operator):
    task = asyncio.create_task(
        sdk.chat.completions.create(model="human-gpt", messages=[{"role": "user", "content": "limit"}])
    )
    row = await operator.pending()
    await operator.inject_error(
        row["id"],
        status=429,
        code="rate_limit_exceeded",
        message="slow down",
        retry_after_s=4,
    )
    with pytest.raises(openai.RateLimitError) as exc:
        await task
    assert exc.value.code == "rate_limit_exceeded"
    assert exc.value.response.headers.get("retry-after") == "4"


class TestRulesEngine:
    @pytest.fixture
    def server_env(self, tmp_path):
        rules = tmp_path / "rules.yaml"
        rules.write_text(
            "unmatched: error\n"
            "rules:\n"
            "  - name: ping\n"
            "    mode: auto\n"
            "    match:\n"
            '      user_regex: "^ping (.+)$"\n'
            "    reply:\n"
            '      text: "pong {{match.1}}"\n'
            "  - name: weather\n"
            "    mode: auto\n"
            "    match:\n"
            "      has_tool: get_weather\n"
            "    tool_call:\n"
            "      name: get_weather\n"
            "      auto_args: true\n"
        )
        return {"RULES_FILE": str(rules)}

    async def test_rules_auto_answer_and_tool_call(self, sdk):
        res = await sdk.chat.completions.create(
            model="human-gpt",
            messages=[{"role": "user", "content": "ping mars"}],
        )
        assert res.choices[0].message.content == "pong mars"

        tool_res = await sdk.chat.completions.create(
            model="human-gpt",
            messages=[{"role": "user", "content": "weather?"}],
            tools=[WEATHER_TOOL],
        )
        call = tool_res.choices[0].message.tool_calls[0]
        assert call.function.name == "get_weather"
        assert "city" in json.loads(call.function.arguments)


async def test_record_and_replay_roundtrip(binary, tmp_path):
    from conftest import Operator, Server

    rec_dir = tmp_path / "fixtures"
    srv1_dir = tmp_path / "s1"
    srv2_dir = tmp_path / "s2"
    srv1_dir.mkdir()
    srv2_dir.mkdir()

    srv1 = Server(binary, srv1_dir, {"RECORD_DIR": str(rec_dir)})
    try:
        async with (
            httpx.AsyncClient(base_url=srv1.base_url + "/api", timeout=10) as op_http,
            openai.AsyncOpenAI(api_key="sk-x", base_url=srv1.base_url + "/v1", max_retries=0) as client,
        ):
            op = Operator(op_http)
            task = asyncio.create_task(
                client.chat.completions.create(model="human-gpt", messages=[{"role": "user", "content": "replay me"}])
            )
            row = await op.pending()
            await op.answer(row["id"], text="recorded ok")
            res1 = await task
            assert res1.choices[0].message.content == "recorded ok"
    finally:
        srv1.stop()

    srv2 = Server(binary, srv2_dir, {"REPLAY_DIR": str(rec_dir)})
    try:
        async with openai.AsyncOpenAI(api_key="sk-x", base_url=srv2.base_url + "/v1", max_retries=0) as client:
            res2 = await client.chat.completions.create(
                model="human-gpt",
                messages=[{"role": "user", "content": "replay me"}],
            )
            assert res2.choices[0].message.content == "recorded ok"
    finally:
        srv2.stop()


async def test_responses_previous_response_id_and_retrieve_delete(sdk, operator):
    t1 = asyncio.create_task(sdk.responses.create(model="human-gpt", input="Remember code 42."))
    r1_row = await operator.pending("/v1/responses")
    await operator.answer(r1_row["id"], text="Stored 42.")
    resp1 = await t1

    fetched = await sdk.responses.retrieve(resp1.id)
    assert fetched.id == resp1.id

    t2 = asyncio.create_task(
        sdk.responses.create(model="human-gpt", previous_response_id=resp1.id, input="What was the code?")
    )
    r2_row = await operator.pending("/v1/responses")
    det = (await operator.client.get(f"/requests/{r2_row['id']}")).json()
    roles_texts = [(m["role"], m.get("text", "")) for m in det["summary"]["messages"]]
    assert any("Remember code 42." in txt for role, txt in roles_texts if role == "user")
    assert any("Stored 42." in txt for role, txt in roles_texts if role == "assistant")
    await operator.answer(r2_row["id"], text="42.")
    resp2 = await t2
    assert resp2.previous_response_id == resp1.id

    await sdk.responses.delete(resp1.id)
    with pytest.raises(openai.NotFoundError):
        await sdk.responses.retrieve(resp1.id)


async def test_reasoning_chat_and_responses_stream(sdk, operator):
    t_chat = asyncio.create_task(
        sdk.chat.completions.create(model="human-gpt", messages=[{"role": "user", "content": "2+2?"}])
    )
    chat_row = await operator.pending()
    await operator.answer(chat_row["id"], text="4", reasoning="Adding 2 and 2 equals 4.")
    comp = await t_chat
    assert comp.choices[0].message.content == "4"
    assert comp.choices[0].message.model_dump().get("reasoning_content") == "Adding 2 and 2 equals 4."
    assert comp.usage.completion_tokens_details.reasoning_tokens > 0

    t_stream = asyncio.create_task(sdk.responses.create(model="human-gpt", input="Think.", stream=True))
    resp_row = await operator.pending("/v1/responses")
    await operator.answer(resp_row["id"], text="Answer.", reasoning="Step one.")
    events = [ev async for ev in await t_stream]
    event_types = [ev.type for ev in events]
    assert "response.reasoning_summary_text.delta" in event_types
    assert "response.reasoning_summary_text.done" in event_types
    completed = events[-1].response
    assert completed.output[0].type == "reasoning"
    assert completed.output[0].summary[0].text == "Step one."
    assert completed.usage.output_tokens_details.reasoning_tokens > 0


async def test_multiturn_rules_and_auto_json(binary, tmp_path):
    from conftest import Operator, Server

    rules_path = tmp_path / "rules.yaml"
    rules_path.write_text(
        "\n".join(
            [
                "rules:",
                "  - name: first_greeting",
                "    mode: auto",
                "    once: true",
                "    match:",
                "      user_regex: '^hi$'",
                "    reply:",
                "      text: 'first only'",
                "  - name: after_tool",
                "    mode: auto",
                "    match:",
                "      last_role: tool",
                "    reply:",
                "      text: 'tool={{last_tool_result}}'",
                "  - name: json_auto",
                "    mode: auto",
                "    match:",
                "      user_regex: 'give json'",
                "    reply:",
                "      auto_json: true",
            ]
        ),
        encoding="utf-8",
    )
    srv = Server(binary, tmp_path, {"RULES_FILE": str(rules_path)})
    try:
        async with (
            httpx.AsyncClient(base_url=srv.base_url + "/api", timeout=10) as op_http,
            openai.AsyncOpenAI(api_key="sk-x", base_url=srv.base_url + "/v1", max_retries=0) as client,
        ):
            op = Operator(op_http)
            r1 = await client.chat.completions.create(model="human-gpt", messages=[{"role": "user", "content": "hi"}])
            assert r1.choices[0].message.content == "first only"

            t2 = asyncio.create_task(
                client.chat.completions.create(model="human-gpt", messages=[{"role": "user", "content": "hi"}])
            )
            pending = await op.pending()
            await op.answer(pending["id"], text="second manual")
            assert (await t2).choices[0].message.content == "second manual"

            r_tool = await client.chat.completions.create(
                model="human-gpt",
                messages=[
                    {"role": "user", "content": "weather?"},
                    {
                        "role": "assistant",
                        "tool_calls": [
                            {"id": "c1", "type": "function", "function": {"name": "get_weather", "arguments": "{}"}}
                        ],
                    },
                    {"role": "tool", "tool_call_id": "c1", "content": "sunny"},
                ],
            )
            assert r_tool.choices[0].message.content == "tool=sunny"

            r_json = await client.chat.completions.create(
                model="human-gpt",
                messages=[{"role": "user", "content": "give json"}],
                response_format={
                    "type": "json_schema",
                    "json_schema": {
                        "name": "city_info",
                        "schema": {
                            "type": "object",
                            "required": ["city"],
                            "properties": {"city": {"type": "string"}},
                        },
                    },
                },
            )
            assert "city" in json.loads(r_json.choices[0].message.content)
    finally:
        srv.stop()


async def test_model_capabilities_update(sdk, operator):
    resp = await operator.client.put(
        "/models/human-gpt",
        json={"description": "No vision", "vision": False, "tool_use": False, "max_model_len": 32000},
    )
    assert resp.status_code == 200
    model = await sdk.models.retrieve("human-gpt")
    raw = model.model_dump()
    assert raw["supports_vision"] is False
    assert raw["max_model_len"] == 32000
    assert raw["input_modalities"] == ["text"]
    assert raw["capabilities"]["tool_use"] is False
