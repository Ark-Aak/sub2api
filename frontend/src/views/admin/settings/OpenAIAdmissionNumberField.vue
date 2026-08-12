<template>
  <label class="block">
    <span class="text-xs font-medium text-gray-600 dark:text-gray-400">{{ label }}</span>
    <div class="relative mt-1">
      <input
        v-model.number="value"
        class="input"
        :class="suffix && 'pr-10'"
        type="number"
        :disabled="disabled"
        :min="min"
        :max="max"
        :step="step"
      />
      <span
        v-if="suffix"
        class="pointer-events-none absolute right-3 top-1/2 -translate-y-1/2 text-xs text-gray-400"
      >
        {{ suffix }}
      </span>
    </div>
  </label>
</template>

<script setup lang="ts">
withDefaults(
  defineProps<{
    label: string;
    min: number;
    max: number;
    step: number;
    suffix?: string;
    disabled?: boolean;
  }>(),
  {
    suffix: "",
    disabled: false,
  },
);

const value = defineModel<number>({ required: true });
</script>
