import { defineComponent } from "vue";
import { flushPromises, mount } from "@vue/test-utils";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import type { AdminGroup } from "@/types";
import GroupsView from "@/views/admin/GroupsView.vue";

const {
  createGroup,
  getCapacitySummary,
  getLiveCapability,
  getModelsListCandidates,
  getUsageSummary,
  listGroups,
  showError,
  showSuccess,
  updateGroup,
} = vi.hoisted(() => ({
  createGroup: vi.fn(),
  getCapacitySummary: vi.fn(),
  getLiveCapability: vi.fn(),
  getModelsListCandidates: vi.fn(),
  getUsageSummary: vi.fn(),
  listGroups: vi.fn(),
  showError: vi.fn(),
  showSuccess: vi.fn(),
  updateGroup: vi.fn(),
}));

vi.mock("@/api/admin", () => ({
  adminAPI: {
    groups: {
      list: listGroups,
      create: createGroup,
      update: updateGroup,
      delete: vi.fn(),
      duplicate: vi.fn(),
      getAll: vi.fn(),
      getModelsListCandidates,
      getUsageSummary,
      getCapacitySummary,
      getLiveCapability,
      updateSortOrder: vi.fn(),
    },
    accounts: {
      list: vi.fn(),
      getById: vi.fn(),
    },
  },
}));

vi.mock("@/stores/app", () => ({
  useAppStore: () => ({ showSuccess, showError }),
}));

vi.mock("@/stores/onboarding", () => ({
  useOnboardingStore: () => ({
    isCurrentStep: vi.fn(() => false),
    nextStep: vi.fn(),
  }),
}));

vi.mock("vue-i18n", async () => {
  const actual = await vi.importActual<typeof import("vue-i18n")>("vue-i18n");
  return {
    ...actual,
    useI18n: () => ({ t: (key: string) => key }),
  };
});

const novelAIGroup = {
  id: 42,
  name: "NovelAI Internal",
  description: null,
  platform: "novelai",
  rate_multiplier: 1,
  rpm_limit: 0,
  is_exclusive: false,
  status: "active",
  subscription_type: "standard",
  daily_limit_usd: null,
  weekly_limit_usd: null,
  monthly_limit_usd: null,
  allow_image_generation: true,
  allow_batch_image_generation: false,
  image_rate_independent: false,
  image_rate_multiplier: 1,
  batch_image_discount_multiplier: 0.5,
  batch_image_hold_multiplier: 0.6,
  image_price_1k: null,
  image_price_2k: null,
  image_price_4k: null,
  novelai_price_per_anlas: 0.003,
  novelai_base_fee: 0.02,
  video_rate_independent: false,
  video_rate_multiplier: 1,
  video_price_480p: null,
  video_price_720p: null,
  video_price_1080p: null,
  web_search_price_per_call: null,
  peak_rate_enabled: false,
  peak_start: "",
  peak_end: "",
  peak_rate_multiplier: 1,
  claude_code_only: false,
  fallback_group_id: null,
  fallback_group_id_on_invalid_request: null,
  allow_messages_dispatch: false,
  allow_live: false,
  default_mapped_model: "",
  messages_dispatch_model_config: undefined,
  require_oauth_only: false,
  require_privacy_set: false,
  model_routing: null,
  model_routing_enabled: false,
  mcp_xml_inject: true,
  supported_model_scopes: [],
  account_count: 1,
  active_account_count: 1,
  rate_limited_account_count: 0,
  models_list_config: undefined,
  sort_order: 10,
  created_at: "2026-08-03T00:00:00Z",
  updated_at: "2026-08-03T00:00:00Z",
} as AdminGroup;

const AppLayoutStub = defineComponent({
  template: "<main><slot /></main>",
});

const TablePageLayoutStub = defineComponent({
  template:
    '<section><slot name="filters" /><slot name="table" /><slot name="pagination" /></section>',
});

const DataTableStub = defineComponent({
  props: {
    data: { type: Array, default: () => [] },
  },
  template:
    '<div><div v-for="row in data" :key="row.id"><slot name="cell-actions" :row="row" /></div></div>',
});

const BaseDialogStub = defineComponent({
  props: {
    show: { type: Boolean, default: false },
  },
  template: '<div v-if="show"><slot /><slot name="footer" /></div>',
});

const SelectStub = defineComponent({
  props: {
    modelValue: { type: [String, Number, Boolean], default: "" },
    options: { type: Array, default: () => [] },
  },
  emits: ["update:modelValue", "change"],
  methods: {
    onChange(event: Event) {
      const value = (event.target as HTMLSelectElement).value;
      this.$emit("update:modelValue", value);
      this.$emit("change", value);
    },
  },
  template: `
    <select :value="modelValue" @change="onChange">
      <option v-for="option in options" :key="String(option.value)" :value="option.value">
        {{ option.label }}
      </option>
    </select>
  `,
});

const mountView = () =>
  mount(GroupsView, {
    global: {
      stubs: {
        AppLayout: AppLayoutStub,
        TablePageLayout: TablePageLayoutStub,
        DataTable: DataTableStub,
        BaseDialog: BaseDialogStub,
        Select: SelectStub,
        Pagination: true,
        ConfirmDialog: true,
        EmptyState: true,
        PlatformIcon: true,
        Icon: true,
        GroupCapacityBadge: true,
        GroupRateMultipliersModal: true,
        GroupRPMOverridesModal: true,
        VueDraggable: true,
      },
    },
  });

describe("GroupsView NovelAI Anlas pricing payload", () => {
  beforeEach(() => {
    localStorage.clear();
    vi.spyOn(console, "error").mockImplementation(() => {});
    for (const fn of [
      createGroup,
      getCapacitySummary,
      getLiveCapability,
      getModelsListCandidates,
      getUsageSummary,
      listGroups,
      showError,
      showSuccess,
      updateGroup,
    ]) {
      fn.mockReset();
    }
    listGroups.mockResolvedValue({
      items: [novelAIGroup],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
    });
    getModelsListCandidates.mockResolvedValue([]);
    getUsageSummary.mockResolvedValue([]);
    getCapacitySummary.mockResolvedValue([]);
    getLiveCapability.mockResolvedValue({ supported: false });
    createGroup.mockResolvedValue(novelAIGroup);
    updateGroup.mockResolvedValue(novelAIGroup);
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("creates a NovelAI group with Anlas price and base fee", async () => {
    const wrapper = mountView();
    await flushPromises();

    await wrapper.get('[data-tour="groups-create-btn"]').trigger("click");
    const form = wrapper.get("#create-group-form");
    await form.get('input[data-tour="group-form-name"]').setValue("NovelAI Study");
    await form.get('select[data-tour="group-form-platform"]').setValue("novelai");
    await flushPromises();

    await form.get('[data-testid="novelai-create-novelai_price_per_anlas"]').setValue("0.0045");
    await form.get('[data-testid="novelai-create-novelai_base_fee"]').setValue("0.031");
    await form.trigger("submit.prevent");
    await flushPromises();

    expect(createGroup).toHaveBeenCalledWith(
      expect.objectContaining({
        name: "NovelAI Study",
        platform: "novelai",
        novelai_price_per_anlas: 0.0045,
        novelai_base_fee: 0.031,
      }),
    );
    wrapper.unmount();
  });

  it("loads and updates Anlas pricing, preserving zero", async () => {
    const wrapper = mountView();
    await flushPromises();

    await wrapper.get('[data-testid="group-edit"]').trigger("click");
    await flushPromises();
    const form = wrapper.get("#edit-group-form");
    expect(
      form.get('[data-testid="novelai-edit-novelai_price_per_anlas"]').element,
    ).toHaveProperty("value", "0.003");
    expect(form.get('[data-testid="novelai-edit-novelai_base_fee"]').element).toHaveProperty(
      "value",
      "0.02",
    );

    await form.get('[data-testid="novelai-edit-novelai_price_per_anlas"]').setValue("0.0051");
    await form.get('[data-testid="novelai-edit-novelai_base_fee"]').setValue("0");
    await form.trigger("submit.prevent");
    await flushPromises();

    expect(updateGroup).toHaveBeenCalledWith(
      42,
      expect.objectContaining({
        platform: "novelai",
        novelai_price_per_anlas: 0.0051,
        novelai_base_fee: 0,
      }),
    );
    wrapper.unmount();
  });
});
