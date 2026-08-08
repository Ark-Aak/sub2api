import { describe, expect, it, vi } from 'vitest'
import { defineComponent } from 'vue'
import { mount } from '@vue/test-utils'

import PlanEditDialog from '../PlanEditDialog.vue'

const { createBalancePackagePlan, updateBalancePackagePlan } = vi.hoisted(() => ({
  createBalancePackagePlan: vi.fn(),
  updateBalancePackagePlan: vi.fn(),
}))

vi.mock('vue-i18n', () => ({
  useI18n: () => ({
    t: (key: string, params?: Record<string, unknown>) => {
      if (key === 'payment.admin.balancePackageCnyPayPreview') return `preview ${params?.amount}`
      if (key === 'payment.admin.balancePackageCnyPayPreviewWithFee') return `fee ${params?.feeRate} ${params?.total}`
      return key
    },
  }),
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showError: vi.fn(),
    showSuccess: vi.fn(),
  }),
}))

vi.mock('@/api/admin/payment', () => ({
  adminPaymentAPI: {
    createBalancePackagePlan,
    updateBalancePackagePlan,
  },
}))

const BaseDialogStub = defineComponent({
  name: 'BaseDialog',
  props: {
    show: Boolean,
    title: String,
    width: String,
  },
  template: '<div v-if="show"><slot /><slot name="footer" /></div>',
})

const SelectStub = defineComponent({
  name: 'SelectStub',
  props: {
    modelValue: [String, Number],
    options: {
      type: Array,
      default: () => [],
    },
    placeholder: String,
  },
  emits: ['update:modelValue'],
  setup(_props, { emit }) {
    const onChange = (event: Event) => {
      const value = (event.target as HTMLSelectElement).value
      emit('update:modelValue', value === '' ? null : Number(value))
    }
    return { onChange }
  },
  template: `
    <select
      :value="modelValue ?? ''"
      @change="onChange"
    >
      <option value="">{{ placeholder }}</option>
      <option
        v-for="option in options"
        :key="option.value"
        :value="option.value"
        :data-platform="option.platform"
      >
        {{ option.label }}
      </option>
    </select>
  `,
})

function mountDialog({
  paymentConfig = null,
}: {
  paymentConfig?: Record<string, unknown> | null
} = {}) {
  return mount(PlanEditDialog, {
    props: {
      show: true,
      plan: null,
      paymentConfig,
    },
    global: {
      stubs: {
        BaseDialog: BaseDialogStub,
        Select: SelectStub,
        Icon: true,
        GroupBadge: true,
      },
    },
  })
}

describe('PlanEditDialog', () => {
  it('shows CNY channel charge using the configured balance package rate and fee', async () => {
    const wrapper = mountDialog({
      paymentConfig: {
        balance_package_usd_to_cny_rate: 7.15,
        recharge_fee_rate: 2.5,
        recharge_fee_mode: 'multiplier',
      },
    })

    await wrapper.findAll('input[type="number"]')[1].setValue('9.99')

    expect(wrapper.text()).toContain('preview')
    expect(wrapper.text()).toContain('¥71.43')
    expect(wrapper.text()).toContain('fee 2.5')
    expect(wrapper.text()).toContain('¥73.22')
  })

  it('shows CNY channel charge using divisor fee mode', async () => {
    const wrapper = mountDialog({
      paymentConfig: {
        balance_package_usd_to_cny_rate: 7.15,
        recharge_fee_rate: 2.5,
        recharge_fee_mode: 'divisor',
      },
    })

    await wrapper.findAll('input[type="number"]')[1].setValue('9.99')

    expect(wrapper.text()).toContain('preview')
    expect(wrapper.text()).toContain('¥71.43')
    expect(wrapper.text()).toContain('fee 2.5')
    expect(wrapper.text()).toContain('¥73.27')
  })

  it('hides the preview when the balance package rate is not configured', async () => {
    const wrapper = mountDialog({
      paymentConfig: {
        balance_package_usd_to_cny_rate: 0,
        recharge_fee_rate: 2.5,
      },
    })

    await wrapper.findAll('input[type="number"]')[1].setValue('9.99')

    expect(wrapper.text()).not.toContain('preview')
    expect(wrapper.text()).not.toContain('¥71.43')
  })

  it('creates a balance package without a subscription group field', async () => {
    createBalancePackagePlan.mockResolvedValue({ data: {} })
    const wrapper = mountDialog()
    const inputs = wrapper.findAll('input')
    await inputs[0].setValue('Starter package')
    await wrapper.findAll('input[type="number"]')[0].setValue('100')
    await wrapper.findAll('input[type="number"]')[1].setValue('20')
    await wrapper.find('textarea').setValue('Package description')
    await wrapper.find('form').trigger('submit')

    expect(createBalancePackagePlan).toHaveBeenCalledWith(expect.objectContaining({
      name: 'Starter package',
      monthly_limit_usd: 100,
      price: 20,
    }))
    expect(createBalancePackagePlan.mock.calls[0][0]).not.toHaveProperty('balance_amount')
    expect(createBalancePackagePlan.mock.calls[0][0]).not.toHaveProperty('group_id')
  })
})
