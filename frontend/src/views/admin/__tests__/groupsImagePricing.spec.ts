import { describe, expect, it } from "vitest";

import {
  DEFAULT_NOVELAI_BASE_FEE,
  DEFAULT_NOVELAI_PRICE_PER_ANLAS,
  imagePricingI18nKey,
  supportsImagePricingPlatform,
  supportsVideoPricingPlatform,
} from "../groupsImagePricing";

describe("NovelAI group image pricing", () => {
  it("provides Anlas pricing defaults", () => {
    expect(DEFAULT_NOVELAI_PRICE_PER_ANLAS).toBe(0.003);
    expect(DEFAULT_NOVELAI_BASE_FEE).toBe(0);
  });

  it("允许图片计费但不误开放视频计费", () => {
    expect(supportsImagePricingPlatform("novelai")).toBe(true);
    expect(supportsVideoPricingPlatform("novelai")).toBe(false);
    expect(imagePricingI18nKey("novelai", "title")).toBe(
      "admin.groups.imagePricing.title",
    );
  });
});
