"""Unit: the `humangpt` CLI entry point resolves settings and forces one worker."""

from __future__ import annotations

import pytest

from humangpt import __main__ as cli
from humangpt.config import DEFAULTS


@pytest.fixture
def uvicorn_calls(monkeypatch):
    """Record uvicorn.run instead of starting a server."""
    calls: list[dict] = []

    def fake_run(app, **kwargs):
        calls.append({"app": app, **kwargs})

    monkeypatch.setattr(cli.uvicorn, "run", fake_run)
    # Process env wins over the .env file, so clear anything the runner exports.
    for key in [*DEFAULTS, "WEB_CONCURRENCY"]:
        monkeypatch.delenv(key, raising=False)
    return calls


@pytest.fixture
def env_file(tmp_path, models_json):
    path = tmp_path / ".env"
    path.write_text(
        "\n".join(
            [
                "HOST=0.0.0.0",
                "PORT=9123",
                f"DB_PATH={tmp_path / 'cli.db'}",
                f"MODELS_CONFIG={models_json}",
            ]
        )
    )
    return path


def test_runs_uvicorn_with_settings_from_env_file(uvicorn_calls, env_file, capsys):
    assert cli.main(["--env-file", str(env_file)]) == 0

    assert len(uvicorn_calls) == 1
    call = uvicorn_calls[0]
    assert call["host"] == "0.0.0.0"
    assert call["port"] == 9123
    assert call["workers"] == 1
    assert call["app"].title == "HumanGPT"

    out = capsys.readouterr().out
    assert "http://0.0.0.0:9123/v1" in out
    assert "API key mode           : any" in out


def test_cli_flags_override_env_file(uvicorn_calls, env_file):
    cli.main(["--env-file", str(env_file), "--host", "127.0.0.2", "--port", "7001"])
    assert uvicorn_calls[0]["host"] == "127.0.0.2"
    assert uvicorn_calls[0]["port"] == 7001


def test_more_than_one_worker_is_refused(uvicorn_calls, env_file, capsys):
    with pytest.raises(SystemExit) as exc:
        cli.main(["--env-file", str(env_file), "--workers", "2"])
    assert exc.value.code == 2
    assert "exactly one uvicorn worker" in capsys.readouterr().err
    assert uvicorn_calls == []


def test_web_concurrency_above_one_is_refused(uvicorn_calls, env_file, monkeypatch):
    monkeypatch.setenv("WEB_CONCURRENCY", "4")
    with pytest.raises(SystemExit, match="single uvicorn worker"):
        cli.main(["--env-file", str(env_file)])
    assert uvicorn_calls == []


def test_missing_env_file_falls_back_to_defaults(uvicorn_calls, tmp_path, monkeypatch, models_json):
    monkeypatch.chdir(tmp_path)
    monkeypatch.setenv("MODELS_CONFIG", str(models_json))
    cli.main(["--env-file", str(tmp_path / "does-not-exist.env")])
    assert uvicorn_calls[0]["host"] == "127.0.0.1"
    assert uvicorn_calls[0]["port"] == 8000
