"""How to point the official openai-python SDK at HumanGPT.

Run the server and TUI first (``humangpt``), then in *another* terminal:

    python examples/sdk_quickstart.py

Each call parks a request in the TUI Queue tab.
Answer them there — press Enter to type a reply (or ``t`` for a tool call)
and the parked client call completes.
"""

from __future__ import annotations

import json

from openai import OpenAI

client = OpenAI(
    api_key="sk-any-value-works-in-any-mode",
    base_url="http://127.0.0.1:8000/v1",
)

print("== 1) normal chat ==")
print("   -> in the TUI Queue tab, press Enter, type a reply, and press Ctrl+S")
completion = client.chat.completions.create(
    model="human-gpt",
    messages=[
        {"role": "system", "content": "You answer like a pirate."},
        {"role": "user", "content": "Say hello."},
    ],
)
print(f"   assistant: {completion.choices[0].message.content!r}")
print(f"   finish_reason: {completion.choices[0].finish_reason}  usage: {completion.usage.model_dump()}")

print("\n== 2) streaming chat ==")
print("   -> press Enter and type words (sent live in word-chunk mode), then Ctrl+S")
stream = client.chat.completions.create(
    model="human-gpt",
    messages=[{"role": "user", "content": "Count to three."}],
    stream=True,
)
pieces = []
for chunk in stream:
    if chunk.choices and chunk.choices[0].delta.content:
        pieces.append(chunk.choices[0].delta.content)
print("   streamed:", repr("".join(pieces)))

print("\n== 3) tool call ==")
print("   -> press t in the Queue tab to pick get_weather, fill city=Paris, and press Ctrl+S")
completion = client.chat.completions.create(
    model="human-gpt",
    messages=[{"role": "user", "content": "Weather in Paris?"}],
    tools=[
        {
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
    ],
    tool_choice="auto",
)
call = completion.choices[0].message.tool_calls[0]
print(f"   finish_reason={completion.choices[0].finish_reason}")
print(f"   tool call: {call.function.name}({json.dumps(json.loads(call.function.arguments))})")

print("\n== 4) Responses API ==")
print("   -> answer the responses request in the TUI Queue tab")
response = client.responses.create(
    model="human-gpt",
    instructions="Be terse.",
    input="What color is the ocean?",
)
text = "".join(
    part.text
    for item in response.output
    if item.type == "message"
    for part in item.content
    if part.type == "output_text"
)
print(f"   response: {text!r}")

print("\nAll four flows completed. Press 2 in the TUI for the History tab audit trail.")
