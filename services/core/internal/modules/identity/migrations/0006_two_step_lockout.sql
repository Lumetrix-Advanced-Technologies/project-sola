-- identity 0006: a durable limit on wrong two-step codes (review 2026-12-08; security.md §9 "Login").
--
-- With a known password, second-step codes could be guessed for ever at about 10 a minute: each challenge allows five
-- codes and a new one costs only another password POST, and the only other limit was a per-minute token bucket in
-- Redis (no persistence there, least-recently-used eviction). Wrong codes are now counted here, per account:
-- mfa_failures since mfa_failures_since (a window of a week from the first wrong code); the 10th locks two-step
-- sign-in until mfa_locked_until (15 minutes, doubling with every further wrong code, at most a day). A correct code
-- clears the count; an operator's reset of two-step login clears everything.
ALTER TABLE identity.users
  ADD COLUMN mfa_failures int NOT NULL DEFAULT 0 CHECK (mfa_failures >= 0),
  ADD COLUMN mfa_failures_since timestamptz,
  ADD COLUMN mfa_locked_until timestamptz;
