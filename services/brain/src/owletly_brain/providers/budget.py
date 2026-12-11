"""Daily LLM budgets: global and per-workspace spend (USD) and tokens, and per-backend request caps.

A call *reserves* its estimate before it goes out (so concurrent calls cannot all slip under a cap) and is then
*committed* with the provider's reported usage, or *released* when it failed before the provider could bill it (the
request still counts toward the backend's daily request cap: the provider counted it too). A call that timed out or
came back truncated, empty or refused keeps its estimate (the chain decides, ``chain.may_have_been_billed``).

* Spend caps only stop calls that cost money: free and self-hosted backends keep answering after the USD cap is hit.
* Token caps stop every backend (the self-hosted model shares one CPU; one noisy workspace must not starve the rest).
* The day starts at local midnight (``utc_offset_h``; Bangladesh is UTC+6 with no daylight saving).
* Counters live in memory. With ``state_path`` they are also written to a small JSON file after each change and read
  back at start-up, so a restart does not hand out a second day's budget.

Prices change; costs here are *estimates* from the configured per-1M-token prices. The provider's invoice is the truth
(kb/runbooks/ai-models.md §5: compare monthly).
"""

from __future__ import annotations

import json
import logging
import os
import tempfile
import threading
import time
from collections.abc import Callable
from dataclasses import dataclass, field
from datetime import UTC, datetime, timedelta
from typing import Any

log = logging.getLogger("owletly_brain.llm.budget")

UNKNOWN_WORKSPACE = "-"


def estimate_tokens(text: str) -> int:
    """A deliberately high token estimate: UTF-8 bytes / 3.

    Bengali letters are 3 bytes and tokenise to roughly one token each in current multilingual tokenizers; English
    averages ~4 characters per token, so this over-reserves English by about a third. Reservations are corrected
    with the provider's real usage after the call.
    """
    return max(1, len(text.encode("utf-8")) // 3)


def cost_usd(
    input_tokens: int, output_tokens: int, price_in_per_mtok: float, price_out_per_mtok: float
) -> float:
    return (input_tokens * price_in_per_mtok + output_tokens * price_out_per_mtok) / 1_000_000


@dataclass
class _Usage:
    requests: int = 0
    tokens: int = 0
    usd: float = 0.0

    def as_dict(self) -> dict[str, Any]:
        return {"requests": self.requests, "tokens": self.tokens, "usd": round(self.usd, 6)}


@dataclass
class Reservation:
    workspace: str
    backend: str
    tokens: int
    usd: float
    done: bool = False


@dataclass
class BudgetLimits:
    global_usd_per_day: float = 0.0  # 0 = no cap
    workspace_usd_per_day: float = 0.0
    global_tokens_per_day: int = 0
    workspace_tokens_per_day: int = 0
    backend_requests_per_day: dict[str, int] = field(default_factory=dict)


class Budget:
    def __init__(
        self,
        limits: BudgetLimits,
        *,
        utc_offset_h: float = 6.0,
        state_path: str | None = None,
        clock: Callable[[], float] = time.time,
    ) -> None:
        self.limits = limits
        self._offset = timedelta(hours=utc_offset_h)
        self._path = state_path
        self._clock = clock
        self._lock = threading.Lock()
        self._day = self._today()
        self._global = _Usage()
        self._workspaces: dict[str, _Usage] = {}
        self._backends: dict[str, _Usage] = {}
        self._save_failed = False
        self._load()

    # ------------------------------------------------------------------------------- day roll -------
    def _today(self) -> str:
        return (datetime.fromtimestamp(self._clock(), UTC) + self._offset).date().isoformat()

    def _roll(self) -> None:
        today = self._today()
        if today != self._day:
            self._day = today
            self._global = _Usage()
            self._workspaces = {}
            self._backends = {}

    # ---------------------------------------------------------------------------- reservation -------
    def check(self, workspace: str, backend: str, tokens: int, usd: float) -> str | None:
        """Why a call of this size may not go out now (``None`` = it may)."""
        with self._lock:
            self._roll()
            return self._why_not(workspace or UNKNOWN_WORKSPACE, backend, tokens, usd)

    def _why_not(self, workspace: str, backend: str, tokens: int, usd: float) -> str | None:
        lim = self.limits
        b = self._backends.get(backend, _Usage())
        w = self._workspaces.get(workspace, _Usage())
        cap = lim.backend_requests_per_day.get(backend, 0)
        if cap and b.requests + 1 > cap:
            return "backend_daily_requests"
        if usd > 0 and lim.global_usd_per_day and self._global.usd + usd > lim.global_usd_per_day:
            return "global_daily_usd"
        if usd > 0 and lim.workspace_usd_per_day and w.usd + usd > lim.workspace_usd_per_day:
            return "workspace_daily_usd"
        if lim.global_tokens_per_day and self._global.tokens + tokens > lim.global_tokens_per_day:
            return "global_daily_tokens"
        if lim.workspace_tokens_per_day and w.tokens + tokens > lim.workspace_tokens_per_day:
            return "workspace_daily_tokens"
        return None

    def reserve(self, workspace: str, backend: str, tokens: int, usd: float) -> Reservation | str:
        """Reserve the estimate, or return the reason it does not fit."""
        workspace = workspace or UNKNOWN_WORKSPACE
        with self._lock:
            self._roll()
            reason = self._why_not(workspace, backend, tokens, usd)
            if reason:
                return reason
            self._add(workspace, backend, requests=1, tokens=tokens, usd=usd)
            self._save()
            return Reservation(workspace, backend, tokens, usd)

    def commit(self, res: Reservation, tokens: int, usd: float) -> None:
        """Replace the reservation's estimate with the real usage."""
        with self._lock:
            if res.done:
                return
            res.done = True
            if self._today() != self._day:  # reserved yesterday: count the real usage today
                self._roll()
                self._add(res.workspace, res.backend, requests=0, tokens=tokens, usd=usd)
            else:
                self._add(
                    res.workspace, res.backend, requests=0, tokens=tokens - res.tokens, usd=usd - res.usd
                )
            self._save()

    def release(self, res: Reservation) -> None:
        """The call failed: give the tokens and money back, keep the request (the provider counted it)."""
        with self._lock:
            if res.done:
                return
            res.done = True
            if self._today() == self._day:
                self._add(res.workspace, res.backend, requests=0, tokens=-res.tokens, usd=-res.usd)
            self._save()

    def _add(self, workspace: str, backend: str, *, requests: int, tokens: int, usd: float) -> None:
        for u in (
            self._global,
            self._workspaces.setdefault(workspace, _Usage()),
            self._backends.setdefault(backend, _Usage()),
        ):
            u.requests += requests
            u.tokens = max(0, u.tokens + tokens)
            u.usd = max(0.0, u.usd + usd)

    # -------------------------------------------------------------------------------- reporting -----
    def snapshot(self, top_workspaces: int = 10) -> dict[str, Any]:
        with self._lock:
            self._roll()
            busiest = sorted(self._workspaces.items(), key=lambda kv: (-kv[1].tokens, kv[0]))[:top_workspaces]
            lim = self.limits
            return {
                "day": self._day,
                "limits": {
                    "global_usd_per_day": lim.global_usd_per_day,
                    "workspace_usd_per_day": lim.workspace_usd_per_day,
                    "global_tokens_per_day": lim.global_tokens_per_day,
                    "workspace_tokens_per_day": lim.workspace_tokens_per_day,
                    "backend_requests_per_day": dict(lim.backend_requests_per_day),
                },
                "global": self._global.as_dict(),
                "backends": {k: v.as_dict() for k, v in sorted(self._backends.items())},
                # workspace ids are opaque tenant UUIDs (no PII); only the busiest are listed
                "top_workspaces": {k: v.as_dict() for k, v in busiest},
                "workspaces_today": len(self._workspaces),
                "persisted": bool(self._path),
            }

    # ------------------------------------------------------------------------------ persistence -----
    def _load(self) -> None:
        if not self._path or not os.path.exists(self._path):
            return
        try:
            with open(self._path, encoding="utf-8") as fh:
                data = json.load(fh)
        except (OSError, ValueError) as exc:
            log.warning(
                json.dumps({"msg": "llm budget state unreadable; starting from zero", "err": str(exc)})
            )
            return
        if data.get("day") != self._day:
            return

        def usage(d: Any) -> _Usage:
            d = d if isinstance(d, dict) else {}
            return _Usage(int(d.get("requests", 0)), int(d.get("tokens", 0)), float(d.get("usd", 0.0)))

        self._global = usage(data.get("global"))
        self._workspaces = {str(k): usage(v) for k, v in (data.get("workspaces") or {}).items()}
        self._backends = {str(k): usage(v) for k, v in (data.get("backends") or {}).items()}

    def _save(self) -> None:
        if not self._path:
            return
        data = {
            "day": self._day,
            "global": self._global.as_dict(),
            "workspaces": {k: v.as_dict() for k, v in self._workspaces.items()},
            "backends": {k: v.as_dict() for k, v in self._backends.items()},
        }
        directory = os.path.dirname(os.path.abspath(self._path))
        try:
            fd, tmp = tempfile.mkstemp(prefix=".llm-budget-", dir=directory)
            with os.fdopen(fd, "w", encoding="utf-8") as fh:
                json.dump(data, fh)
            os.replace(tmp, self._path)
        except OSError as exc:  # never fail a chat reply because the state file is not writable
            if not self._save_failed:  # once, not on every call
                log.warning(json.dumps({"msg": "llm budget state not saved", "err": str(exc)}))
            self._save_failed = True
        else:
            self._save_failed = False
