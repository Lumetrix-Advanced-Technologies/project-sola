"""A small circuit breaker per LLM backend.

* **closed** — calls go through; ``failures`` consecutive service failures open the circuit.
* **open** — calls are skipped until the cooldown ends; the cooldown doubles after each failed trial, up to
  ``max_cooldown_s``. A ``rate_limited`` or ``auth`` failure opens it at once (``Retry-After`` is honoured,
  bounded by the maximum), because retrying those only burns quota or fills logs.
* **half-open** — after the cooldown exactly one trial call goes through; success closes the circuit, failure
  re-opens it.

Only failures of the *service* count (timeouts, connection errors, 5xx, 404, 429, auth, unreadable responses). A
model that answers badly (empty, truncated, refused) or one request the server refused (a prompt longer than the
context, a rejected parameter) is not a sick service: those reasons never open the circuit.
"""

from __future__ import annotations

import time
from collections.abc import Callable
from dataclasses import dataclass

# LLMError reasons that say nothing about the backend's health.
SOFT_REASONS = frozenset({"empty", "truncated", "refusal", "bad_output", "context_overflow", "bad_request"})
# Reasons that open the circuit immediately.
IMMEDIATE_REASONS = frozenset({"rate_limited", "auth"})

CLOSED, OPEN, HALF_OPEN = "closed", "open", "half_open"


def counts_as_failure(reason: str) -> bool:
    return reason not in SOFT_REASONS


@dataclass
class BreakerSnapshot:
    state: str
    consecutive_failures: int
    open_for_s: float
    last_reason: str | None
    opened_total: int


class CircuitBreaker:
    def __init__(
        self,
        failures: int = 3,
        cooldown_s: float = 30.0,
        max_cooldown_s: float = 900.0,
        clock: Callable[[], float] = time.monotonic,
    ) -> None:
        self.threshold = max(1, failures)
        self.base_cooldown = cooldown_s
        self.max_cooldown = max(cooldown_s, max_cooldown_s)
        self._clock = clock
        self._state = CLOSED
        self._failures = 0
        self._cooldown = cooldown_s
        self._open_until = 0.0
        self._trial_in_flight = False
        self._last_reason: str | None = None
        self._opened_total = 0

    @property
    def state(self) -> str:
        if self._state == OPEN and self._clock() >= self._open_until:
            return HALF_OPEN
        return self._state

    def allow(self) -> bool:
        """True when a call may go out now (claims the single half-open trial)."""
        if self._state == CLOSED:
            return True
        if self._state == OPEN:
            if self._clock() < self._open_until:
                return False
            self._state = HALF_OPEN
            self._trial_in_flight = False
        if self._trial_in_flight:
            return False
        self._trial_in_flight = True
        return True

    def success(self) -> None:
        self._state = CLOSED
        self._failures = 0
        self._cooldown = self.base_cooldown
        self._trial_in_flight = False

    def release(self) -> None:
        """The call ended without saying anything about the backend's health (soft failure, cancellation)."""
        if self._state == HALF_OPEN:
            self._trial_in_flight = False

    def failure(self, reason: str, retry_after: float | None = None) -> None:
        if not counts_as_failure(reason):
            self.release()
            return
        self._last_reason = reason
        self._failures += 1
        if self._state == HALF_OPEN:
            self._open(min(self.max_cooldown, self._cooldown * 2), retry_after)
            return
        if reason in IMMEDIATE_REASONS:
            self._open(self.max_cooldown if reason == "auth" else self._cooldown, retry_after)
        elif self._failures >= self.threshold:
            self._open(self._cooldown, retry_after)

    def _open(self, cooldown: float, retry_after: float | None) -> None:
        if retry_after is not None and retry_after > 0:
            cooldown = max(cooldown, min(retry_after, self.max_cooldown))
        self._cooldown = cooldown
        self._state = OPEN
        self._open_until = self._clock() + cooldown
        self._trial_in_flight = False
        self._opened_total += 1

    def snapshot(self) -> BreakerSnapshot:
        state = self.state
        remaining = max(0.0, self._open_until - self._clock()) if state == OPEN else 0.0
        return BreakerSnapshot(
            state, self._failures, round(remaining, 1), self._last_reason, self._opened_total
        )
