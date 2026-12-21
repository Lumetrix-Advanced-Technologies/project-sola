"""``python -m owletly_brain`` / ``owletly-brain`` — run the HTTP service with uvicorn.

Host/port come from ``OWLETLY_BRAIN_HOST`` (default 127.0.0.1) / ``OWLETLY_BRAIN_PORT`` (default 8090).
"""

from __future__ import annotations

import json
import logging
import sys


class _JsonFormatter(logging.Formatter):
    def format(self, record: logging.LogRecord) -> str:
        msg = record.getMessage()
        payload: dict[str, object]
        try:
            parsed = json.loads(msg) if msg.startswith("{") else None
        except ValueError:
            parsed = None
        payload = parsed if isinstance(parsed, dict) else {"msg": msg}
        payload = {"level": record.levelname.lower(), "logger": record.name, **payload}
        if record.exc_info:
            payload["exc"] = self.formatException(record.exc_info)
        return json.dumps(payload, ensure_ascii=False)


def configure_logging(level: str) -> None:
    handler = logging.StreamHandler(sys.stdout)
    handler.setFormatter(_JsonFormatter())
    root = logging.getLogger()
    root.handlers[:] = [handler]
    root.setLevel(level)


def main() -> None:
    import uvicorn

    from .config import Settings

    settings = Settings.from_env()
    configure_logging(settings.log_level)
    uvicorn.run(
        "owletly_brain.main:create_app",
        factory=True,
        host=settings.host,
        port=settings.port,
        log_config=None,  # keep our JSON logging
        access_log=False,  # RequestContextMiddleware logs requests without bodies/query strings
        proxy_headers=True,
    )


if __name__ == "__main__":
    main()
