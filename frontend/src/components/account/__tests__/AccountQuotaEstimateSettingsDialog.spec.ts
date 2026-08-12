import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import AccountQuotaEstimateSettingsDialog from '../AccountQuotaEstimateSettingsDialog.vue'

const { updateSettings, showSuccess, showError } = vi.hoisted(() => ({
  updateSettings: vi.fn(),
  showSuccess: vi.fn(),
  showError: vi.fn()
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    settings: {
      updateAccountQuotaEstimateSettings: updateSettings
    }
  }
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({ showSuccess, showError })
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({ t: (key: string) => key })
  }
})

const BaseDialogStub = {
  props: ['show', 'title'],
  emits: ['close'],
  template: '<div v-if="show"><slot /><slot name="footer" /></div>'
}

const mountDialog = () => mount(AccountQuotaEstimateSettingsDialog, {
  props: {
    show: true,
    settings: {
      low_quality_threshold_usd: 100,
      high_quality_threshold_usd: 120
    }
  },
  global: {
    stubs: { BaseDialog: BaseDialogStub }
  }
})

describe('AccountQuotaEstimateSettingsDialog', () => {
  beforeEach(() => {
    updateSettings.mockReset()
    showSuccess.mockReset()
    showError.mockReset()
  })

  it('loads current thresholds and saves the updated values', async () => {
    updateSettings.mockResolvedValue({
      low_quality_threshold_usd: 95,
      high_quality_threshold_usd: 135
    })
    const wrapper = mountDialog()

    expect((wrapper.get('[data-test="quota-estimate-low-threshold"]').element as HTMLInputElement).value).toBe('100')
    expect((wrapper.get('[data-test="quota-estimate-high-threshold"]').element as HTMLInputElement).value).toBe('120')

    await wrapper.get('[data-test="quota-estimate-low-threshold"]').setValue('95')
    await wrapper.get('[data-test="quota-estimate-high-threshold"]').setValue('135')
    await wrapper.get('[data-test="quota-estimate-save"]').trigger('click')
    await flushPromises()

    expect(updateSettings).toHaveBeenCalledWith({
      low_quality_threshold_usd: 95,
      high_quality_threshold_usd: 135
    })
    expect(wrapper.emitted('saved')?.[0]).toEqual([{
      low_quality_threshold_usd: 95,
      high_quality_threshold_usd: 135
    }])
    expect(wrapper.emitted('close')).toHaveLength(1)
    expect(showSuccess).toHaveBeenCalledWith('admin.accounts.quotaEstimate.saveSuccess')
  })

  it('rejects equal or reversed thresholds before calling the API', async () => {
    const wrapper = mountDialog()

    await wrapper.get('[data-test="quota-estimate-low-threshold"]').setValue('130')
    await wrapper.get('[data-test="quota-estimate-high-threshold"]').setValue('120')
    await wrapper.get('[data-test="quota-estimate-save"]').trigger('click')

    expect(wrapper.get('[data-test="quota-estimate-validation-error"]').text())
      .toBe('admin.accounts.quotaEstimate.thresholdOrderError')
    expect(updateSettings).not.toHaveBeenCalled()
  })
})
