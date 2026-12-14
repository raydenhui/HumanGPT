"""Run the official openai Python SDK against the Go binary.

Each test starts a fresh `humangpt serve` on a free port with its own database,
drives the SDK over real HTTP, and answers through the operator API. Set
HUMANGPT_BIN to test a prebuilt binary; otherwise the binary is built once per
session with `go build`.
"""

from __future__ import annotations

import asyncio
import os
import shutil
import socket
import subprocess
import sys
import time
from pathlib import Path

import httpx
import pytest
import pytest_asyncio
from openai import AsyncOpenAI

ROOT = Path(__file__).resolve().parent.parent


@pytest.fixture(scope="session")
def binary(tmp_path_factory) -> Path:
    prebuilt = os.environ.get("HUMANGPT_BIN")
    if prebuilt:
        return Path(prebuilt)
    go = shutil.which("go")
    if go is None:
        pytest.skip("go is not installed and HUMANGPT_BIN is not set")
    out = tmp_path_factory.mktemp("bin") / ("humangpt.exe" if sys.platform == "win32" else "humangpt")
    subprocess.run([go, "build", "-o", str(out), "./cmd/humangpt"], cwd=ROOT, check=True)
    return out


def free_port() -> int:
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


class Server:
    def __init__(self, binary: Path, tmp: Path, env: dict[str, str]):
        self.port = free_port()
        self.base_url = f"http://127.0.0.1:{self.port}"
        full_env = {k: v for k, v in os.environ.items() if k not in {"OPENAI_API_KEY", "OPERATOR_TOKEN"}}
        full_env.update({"MOCK_REQUEST_TIMEOUT_S": "60", **env})
        self.proc = subprocess.Popen(
            [
                str(binary), "serve",
                "--port", str(self.port),
                "--db", str(tmp / "compat.db"),
                "--env-file", str(tmp / "missing.env"),
            ],
            env=full_env,
            stdout=subprocess.PIPE,
            stderr=subprocess.STDOUT,
        )
        deadline = time.time() + 10
        while time.time() < deadline:
            try:
                if httpx.get(self.base_url + "/healthz", timeout=0.5).status_code == 200:
                    return
            except httpx.HTTPError:
                time.sleep(0.05)
        self.stop()
        raise RuntimeError("humangpt did not start")

    def stop(self) -> None:
        if self.proc.poll() is None:
            self.proc.terminate()
            try:
                self.proc.wait(timeout=5)
            except subprocess.TimeoutExpired:
                self.proc.kill()


@pytest.fixture
def server_env() -> dict[str, str]:
    """Extra environment for the server; override in a test module."""
    return {}


@pytest.fixture
def server(binary, tmp_path, server_env):
    srv = Server(binary, tmp_path, server_env)
    yield srv
    srv.stop()


@pytest_asyncio.fixture
async def operator(server):
    async with httpx.AsyncClient(base_url=server.base_url + "/api", timeout=10) as client:
        yield Operator(client)


@pytest_asyncio.fixture
async def sdk(server):
    client = AsyncOpenAI(api_key="sk-anything", base_url=server.base_url + "/v1", max_retries=0, timeout=30)
    yield client
    await client.close()


class Operator:
    """The operator API, as a TUI would use it."""

    def __init__(self, client: httpx.AsyncClient):
        self.client = client

    async def pending(self, endpoint: str = "/v1/chat/completions") -> dict:
        for _ in range(400):
            resp = await self.client.get("/requests")
            rows = [r for r in resp.json()["requests"] if r["endpoint"] == endpoint]
            if rows:
                return rows[0]
            await asyncio.sleep(0.01)
        raise AssertionError(f"no pending {endpoint} request")

    async def answer(self, request_id: str, **payload) -> httpx.Response:
        resp = await self.client.post(f"/requests/{request_id}/answer", json=payload)
        assert resp.status_code == 200, resp.text
        return resp

    async def delta(self, request_id: str, text: str) -> None:
        resp = await self.client.post(f"/requests/{request_id}/delta", json={"text": text})
        assert resp.status_code == 200, resp.text

    async def action(self, request_id: str, name: str) -> None:
        resp = await self.client.post(f"/requests/{request_id}/{name}")
        assert resp.status_code == 200, resp.text

    async def inject_error(self, request_id: str, **payload) -> httpx.Response:
        resp = await self.client.post(f"/requests/{request_id}/error", json=payload)
        assert resp.status_code == 200, resp.text
        return resp
