# OpenAI admission scheduler WIP

This branch intentionally preserves an incomplete, unverified scheduler rewrite.
It must not be deployed as-is.

Known remaining work at the time it was archived:

- finish last-known-good admission-policy behavior and its regression tests;
- finish legal sticky health-cohort changes without accepting stale terminal telemetry;
- update remaining sticky migration store call sites and test doubles;
- complete Redis Lua compatibility and stale account/revision/cohort tests;
- complete WaitPlan, health-routing, backend, and frontend low-memory test passes.

The production deployment was not changed by this WIP archive.
