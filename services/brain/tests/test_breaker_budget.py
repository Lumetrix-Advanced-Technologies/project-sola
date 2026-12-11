"""Circuit breaker and daily budgets of the LLM provider chain (fake clocks, no sleeping)."""

from __future__ import annotations

import json
from datetime import UTC, datetime
from pathlib import Path

import pytest

from owletly_brain.providers.breaker import CLOSED, HALF_OPEN, OPEN, CircuitBreaker
from owletly_brain.providers.budget import Budget, BudgetLimits, Reservation, cost_usd, estimate_tokens


class Clock:
    def __init__(self, t: float = 1000.0) -> None:
        self.t = t

    def __call__(self) -> float:
        return self.t


# ================================================================================= breaker =====
def test_opens_after_consecutive_failures_and_skips_during_cooldown() -> None:
    clock = Clock()
    b = CircuitBreaker(failures=3, cooldown_s=30, max_cooldown_s=900, clock=clock)
    for _ in range(2):
        assert b.allow()
        b.failure("timeout")
    assert b.state == CLOSED and b.allow()
    b.failure("connection")
    assert b.state == OPEN and not b.allow()
    clock.t += 29.9
    assert not b.allow()


def test_success_resets_the_failure_count() -> None:
    b = CircuitBreaker(failures=2, clock=Clock())
    b.failure("timeout")
    b.success()
    b.failure("timeout")
    assert b.state == CLOSED


def test_half_open_lets_exactly_one_trial_through() -> None:
    clock = Clock()
    b = CircuitBreaker(failures=1, cooldown_s=10, max_cooldown_s=100, clock=clock)
    b.failure("api_status_500")
    clock.t += 10
    assert b.state == HALF_OPEN
    assert b.allow() is True
    assert b.allow() is False  # the trial is in flight
    b.success()
    assert b.state == CLOSED and b.allow()


def test_failed_trial_doubles_the_cooldown_up_to_the_maximum() -> None:
    clock = Clock()
    b = CircuitBreaker(failures=1, cooldown_s=10, max_cooldown_s=25, clock=clock)
    b.failure("timeout")
    for expected in (20, 25, 25):
        clock.t += 1000
        assert b.allow()
        b.failure("timeout")
        assert b.snapshot().open_for_s == expected


def test_rate_limit_opens_at_once_and_honours_retry_after() -> None:
    clock = Clock()
    b = CircuitBreaker(failures=5, cooldown_s=10, max_cooldown_s=300, clock=clock)
    b.failure("rate_limited", retry_after=120)
    assert b.state == OPEN and b.snapshot().open_for_s == 120
    b2 = CircuitBreaker(failures=5, cooldown_s=10, max_cooldown_s=300, clock=clock)
    b2.failure("rate_limited", retry_after=86400)  # bounded by the maximum
    assert b2.snapshot().open_for_s == 300


def test_auth_failure_opens_for_the_maximum() -> None:
    b = CircuitBreaker(failures=5, cooldown_s=10, max_cooldown_s=900, clock=Clock())
    b.failure("auth")
    assert b.state == OPEN and b.snapshot().open_for_s == 900


@pytest.mark.parametrize(
    "reason", ["empty", "truncated", "refusal", "bad_output", "context_overflow", "bad_request"]
)
def test_bad_answers_do_not_open_the_circuit(reason: str) -> None:
    b = CircuitBreaker(failures=1, clock=Clock())
    b.failure(reason)
    assert b.state == CLOSED


def test_soft_failure_releases_the_half_open_trial() -> None:
    clock = Clock()
    b = CircuitBreaker(failures=1, cooldown_s=5, clock=clock)
    b.failure("timeout")
    clock.t += 5
    assert b.allow()
    b.failure("empty")  # says nothing about health: the next call may try again
    assert b.allow()


# ================================================================================== budget =====
def wall(year: int, month: int, day: int, hour: int, minute: int = 0) -> Clock:
    return Clock(datetime(year, month, day, hour, minute, tzinfo=UTC).timestamp())


def test_estimates() -> None:
    assert estimate_tokens("hello world!") == 4
    assert estimate_tokens("দাম কত") >= 5  # Bengali: 3 bytes per letter
    assert cost_usd(1_000_000, 0, 0.10, 0.40) == pytest.approx(0.10)
    assert cost_usd(1000, 500, 0.10, 0.40) == pytest.approx(0.0003)


def test_workspace_token_cap_stops_every_backend() -> None:
    b = Budget(BudgetLimits(workspace_tokens_per_day=1000), clock=wall(2026, 12, 7, 6))
    assert isinstance(b.reserve("ws-a", "selfhosted", 900, 0.0), Reservation)
    assert b.reserve("ws-a", "selfhosted", 200, 0.0) == "workspace_daily_tokens"
    assert isinstance(b.reserve("ws-b", "selfhosted", 900, 0.0), Reservation)  # other workspaces unaffected


def test_usd_caps_stop_paid_backends_only() -> None:
    b = Budget(BudgetLimits(global_usd_per_day=0.01, workspace_usd_per_day=0.005), clock=wall(2026, 12, 7, 6))
    assert isinstance(b.reserve("ws-a", "gemini", 100, 0.004), Reservation)
    assert b.reserve("ws-a", "gemini", 100, 0.004) == "workspace_daily_usd"
    assert isinstance(b.reserve("ws-b", "gemini", 100, 0.005), Reservation)
    assert b.reserve("ws-c", "gemini", 100, 0.004) == "global_daily_usd"
    assert isinstance(b.reserve("ws-c", "selfhosted", 100, 0.0), Reservation)  # free keeps answering


def test_backend_daily_request_cap() -> None:
    b = Budget(BudgetLimits(backend_requests_per_day={"openrouter": 2}), clock=wall(2026, 12, 7, 6))
    for _ in range(2):
        res = b.reserve("ws", "openrouter", 10, 0.0)
        assert isinstance(res, Reservation)
        b.release(res)  # a failed call still counts as a request
    assert b.reserve("ws", "openrouter", 10, 0.0) == "backend_daily_requests"
    assert isinstance(b.reserve("ws", "groq", 10, 0.0), Reservation)


def test_commit_replaces_the_estimate_and_release_gives_it_back() -> None:
    b = Budget(BudgetLimits(), clock=wall(2026, 12, 7, 6))
    res = b.reserve("ws", "gemini", 1000, 0.01)
    assert isinstance(res, Reservation)
    b.commit(res, 300, 0.002)
    b.commit(res, 9999, 9.0)  # idempotent
    snap = b.snapshot()
    assert snap["global"] == {"requests": 1, "tokens": 300, "usd": 0.002}
    res2 = b.reserve("ws", "gemini", 500, 0.005)
    assert isinstance(res2, Reservation)
    b.release(res2)
    assert b.snapshot()["global"] == {"requests": 2, "tokens": 300, "usd": 0.002}
    assert b.snapshot()["top_workspaces"]["ws"]["requests"] == 2


def test_day_rolls_at_dhaka_midnight() -> None:
    clock = wall(2026, 12, 7, 17, 59)  # 23:59 in Dhaka (UTC+6)
    b = Budget(BudgetLimits(workspace_tokens_per_day=100), utc_offset_h=6, clock=clock)
    assert isinstance(b.reserve("ws", "selfhosted", 100, 0.0), Reservation)
    assert b.reserve("ws", "selfhosted", 1, 0.0) == "workspace_daily_tokens"
    clock.t += 60  # 00:00 in Dhaka
    assert b.snapshot()["day"] == "2026-12-08"
    assert isinstance(b.reserve("ws", "selfhosted", 100, 0.0), Reservation)


def test_commit_after_midnight_counts_on_the_new_day() -> None:
    clock = wall(2026, 12, 7, 17, 59)
    b = Budget(BudgetLimits(), utc_offset_h=6, clock=clock)
    res = b.reserve("ws", "gemini", 1000, 0.01)
    assert isinstance(res, Reservation)
    clock.t += 120
    b.commit(res, 400, 0.004)
    assert b.snapshot()["global"] == {"requests": 0, "tokens": 400, "usd": 0.004}


def test_state_survives_a_restart_on_the_same_day(tmp_path: Path) -> None:
    path = str(tmp_path / "budget.json")
    clock = wall(2026, 12, 7, 6)
    b = Budget(BudgetLimits(workspace_tokens_per_day=1000), state_path=path, clock=clock)
    res = b.reserve("ws", "selfhosted", 800, 0.0)
    assert isinstance(res, Reservation)
    b.commit(res, 800, 0.0)
    again = Budget(BudgetLimits(workspace_tokens_per_day=1000), state_path=path, clock=clock)
    assert again.reserve("ws", "selfhosted", 300, 0.0) == "workspace_daily_tokens"
    clock.t += 86400  # next day: the file is stale
    fresh = Budget(BudgetLimits(workspace_tokens_per_day=1000), state_path=path, clock=clock)
    assert isinstance(fresh.reserve("ws", "selfhosted", 300, 0.0), Reservation)


def test_unreadable_or_unwritable_state_never_breaks_a_call(tmp_path: Path) -> None:
    bad = tmp_path / "budget.json"
    bad.write_text("{not json", encoding="utf-8")
    b = Budget(BudgetLimits(), state_path=str(bad), clock=wall(2026, 12, 7, 6))
    assert isinstance(b.reserve("ws", "selfhosted", 10, 0.0), Reservation)
    assert json.loads(bad.read_text(encoding="utf-8"))["global"]["requests"] == 1
    nowhere = Budget(
        BudgetLimits(), state_path=str(tmp_path / "missing-dir" / "b.json"), clock=wall(2026, 12, 7, 6)
    )
    assert isinstance(nowhere.reserve("ws", "selfhosted", 10, 0.0), Reservation)


def test_unknown_workspace_has_its_own_bucket() -> None:
    b = Budget(BudgetLimits(workspace_tokens_per_day=100), clock=wall(2026, 12, 7, 6))
    assert isinstance(b.reserve("", "selfhosted", 100, 0.0), Reservation)
    assert b.reserve("", "selfhosted", 1, 0.0) == "workspace_daily_tokens"
    assert "-" in b.snapshot()["top_workspaces"]


def test_unwritable_state_is_logged_once(tmp_path: Path, caplog: pytest.LogCaptureFixture) -> None:
    b = Budget(
        BudgetLimits(), state_path=str(tmp_path / "missing-dir" / "b.json"), clock=wall(2026, 12, 7, 6)
    )
    with caplog.at_level("WARNING", logger="owletly_brain.llm.budget"):
        for _ in range(5):
            res = b.reserve("ws", "selfhosted", 10, 0.0)
            assert isinstance(res, Reservation)
            b.commit(res, 10, 0.0)
    assert sum("not saved" in r.message for r in caplog.records) == 1
