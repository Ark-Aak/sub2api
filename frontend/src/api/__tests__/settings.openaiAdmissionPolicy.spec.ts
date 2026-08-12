import { describe, expect, it } from "vitest";

import {
  defaultOpenAIAdmissionPolicySettings,
  equalOpenAIAdmissionPolicySettings,
  getOpenAIAdmissionPolicyValidationIssue,
  normalizeOpenAIAdmissionPolicySettings,
  parseOpenAIAdmissionGroupAllowlist,
} from "../admin/settings";

describe("OpenAI admission policy settings", () => {
  it("provides the backend-compatible safety defaults", () => {
    const policy = defaultOpenAIAdmissionPolicySettings();

    expect(policy.mode).toBe("off");
    expect(policy.admission.require_fresh_slot).toBe(true);
    expect(policy.admission.reserve_before_forward).toBe(true);
    expect(policy.lease.disconnect_policy).toBe("hold_until_upstream_drain");
    expect(policy.sticky.commit_point).toBe("first_semantic_output");
    expect(policy.sticky.mutation_mode).toBe("versioned_cas");
    expect(policy.rollout.percentage).toBe(0);
    expect(policy.auto_rollback.enabled).toBe(false);
  });

  it("deep-merges older payloads without sharing nested state", () => {
    const first = normalizeOpenAIAdmissionPolicySettings({
      mode: "shadow",
      sticky: { absolute_ttft_ms: 12_000 },
      rollout: { group_allowlist: [7, 9] },
      auto_rollback: { enabled: true },
    });
    const second = normalizeOpenAIAdmissionPolicySettings();

    expect(first.mode).toBe("shadow");
    expect(first.sticky.absolute_ttft_ms).toBe(12_000);
    expect(first.sticky.sample_window).toBe(16);
    expect(first.rollout.group_allowlist).toEqual([7, 9]);
    expect(first.auto_rollback.enabled).toBe(false);

    first.rollout.group_allowlist.push(11);
    expect(second.rollout.group_allowlist).toEqual([]);
  });

  it("rejects malformed rollout allowlists instead of widening them to all groups", () => {
    expect(parseOpenAIAdmissionGroupAllowlist(" ")).toEqual([]);
    expect(parseOpenAIAdmissionGroupAllowlist("1, 7 7;12")).toEqual([1, 7, 12]);
    expect(parseOpenAIAdmissionGroupAllowlist("abc")).toBeNull();
    expect(parseOpenAIAdmissionGroupAllowlist("1, -1")).toBeNull();
    expect(parseOpenAIAdmissionGroupAllowlist("9007199254740992")).toBeNull();
  });

  it("compares normalized policy responses for save confirmation", () => {
    const requested = defaultOpenAIAdmissionPolicySettings();
    const confirmed = normalizeOpenAIAdmissionPolicySettings(requested);
    expect(equalOpenAIAdmissionPolicySettings(requested, confirmed)).toBe(true);
    confirmed.mode = "active";
    expect(equalOpenAIAdmissionPolicySettings(requested, confirmed)).toBe(false);
    expect(equalOpenAIAdmissionPolicySettings(requested, undefined)).toBe(false);
  });

  it("accepts the complete backend-compatible default policy", () => {
    expect(
      getOpenAIAdmissionPolicyValidationIssue(
        defaultOpenAIAdmissionPolicySettings(),
      ),
    ).toBeNull();
  });

  it("rejects blank and fractional values for integer fields", () => {
    const blank = defaultOpenAIAdmissionPolicySettings();
    blank.admission.max_reselect_attempts = "" as unknown as number;
    expect(getOpenAIAdmissionPolicyValidationIssue(blank)).toEqual({
      kind: "integer_range",
      field: "admission.max_reselect_attempts",
      min: 0,
      max: 8,
    });

    const fractional = defaultOpenAIAdmissionPolicySettings();
    fractional.rollout.percentage = 0.5;
    expect(getOpenAIAdmissionPolicyValidationIssue(fractional)).toEqual({
      kind: "integer_range",
      field: "rollout.percentage",
      min: 0,
      max: 100,
    });
  });

  it("mirrors backend cross-field policy constraints", () => {
    type Policy = ReturnType<typeof defaultOpenAIAdmissionPolicySettings>;
    const cases: Array<{
      mutate: (policy: Policy) => void;
      expected: ReturnType<typeof getOpenAIAdmissionPolicyValidationIssue>;
    }> = [
      {
        mutate: (policy) => {
          policy.admission.total_wait_timeout_ms = 1_000;
          policy.admission.wait_slice_ms = 1_001;
        },
        expected: {
          kind: "not_greater_than",
          field: "admission.wait_slice_ms",
          limit_field: "admission.total_wait_timeout_ms",
        },
      },
      {
        mutate: (policy) => {
          policy.lease.renew_interval_seconds = 30;
          policy.lease.fail_closed_after_seconds = 30;
        },
        expected: {
          kind: "less_than",
          field: "lease.renew_interval_seconds",
          limit_field: "lease.fail_closed_after_seconds",
        },
      },
      {
        mutate: (policy) => {
          policy.sticky.min_samples = 17;
        },
        expected: {
          kind: "not_greater_than",
          field: "sticky.min_samples",
          limit_field: "sticky.sample_window",
        },
      },
      {
        mutate: (policy) => {
          policy.sticky.consecutive_slow = 17;
        },
        expected: {
          kind: "not_greater_than",
          field: "sticky.consecutive_slow",
          limit_field: "sticky.sample_window",
        },
      },
      {
        mutate: (policy) => {
          policy.sticky.slow_window = 17;
        },
        expected: {
          kind: "not_greater_than",
          field: "sticky.slow_window",
          limit_field: "sticky.sample_window",
        },
      },
      {
        mutate: (policy) => {
          policy.sticky.slow_count = 9;
        },
        expected: {
          kind: "not_greater_than",
          field: "sticky.slow_count",
          limit_field: "sticky.slow_window",
        },
      },
      {
        mutate: (policy) => {
          policy.sticky.max_cooldown_seconds = 299;
        },
        expected: {
          kind: "not_less_than",
          field: "sticky.max_cooldown_seconds",
          limit_field: "sticky.cooldown_seconds",
        },
      },
      {
        mutate: (policy) => {
          policy.migration.minimum_backup_health_samples = 17;
        },
        expected: {
          kind: "not_greater_than",
          field: "migration.minimum_backup_health_samples",
          limit_field: "sticky.sample_window",
        },
      },
    ];

    for (const testCase of cases) {
      const policy = defaultOpenAIAdmissionPolicySettings();
      testCase.mutate(policy);
      expect(getOpenAIAdmissionPolicyValidationIssue(policy)).toEqual(
        testCase.expected,
      );
    }
  });

  it("rejects non-finite rates and fixed safety invariant changes", () => {
    const rate = defaultOpenAIAdmissionPolicySettings();
    rate.sticky.error_rate_threshold = Number.NaN;
    expect(getOpenAIAdmissionPolicyValidationIssue(rate)).toEqual({
      kind: "number_range",
      field: "sticky.error_rate_threshold",
      min: 0,
      max: 1,
    });

    const rollback = defaultOpenAIAdmissionPolicySettings();
    rollback.auto_rollback.enabled = true;
    expect(getOpenAIAdmissionPolicyValidationIssue(rollback)).toEqual({
      kind: "unsupported_value",
      field: "auto_rollback.enabled",
    });
  });
});
