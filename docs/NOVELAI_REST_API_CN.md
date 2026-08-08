# NovelAI REST API 接入说明

Sub2API 将 NovelAI 原生图片接口封装为 OpenAI 风格的同步 REST 接口。客户端只需要使用自己的 Sub2API API Key；NovelAI Token 由管理员保存在 NovelAI 账号中，不会暴露给调用方。

## 管理端配置

1. 在“账号管理”中新建账号，平台选择 `NovelAI`，账号类型选择 `API Key`。
2. 将 NovelAI persistent access token 填入 Token 字段。默认上游地址为 `https://image.novelai.net`，一般无需修改。
3. 使用“测试账号”执行只读的 `GET /user/subscription`。测试不会生成图片或消耗 Anlas。
4. 创建平台为 `NovelAI` 的分组，启用图片生成，并设置每 Anlas 单价与基础收费。
5. 将 NovelAI 账号关联到该分组，并给用户的 API Key 选择该分组。

渠道决定一组账号如何参与调度，分组决定 API Key 能访问哪个平台、使用哪些渠道和采用什么计费配置。NovelAI 请求只会选择 NovelAI 平台的账号，不会回退到 OpenAI 或 Grok 账号。

## 请求

```http
POST /v1/images/generations HTTP/1.1
Host: api.example.com
Authorization: Bearer sk-sub2api-example
Content-Type: application/json
Accept: application/json
```

最小请求：

```json
{
  "prompt": "1girl, outdoors, cinematic lighting"
}
```

完整请求：

```json
{
  "model": "nai-diffusion-4-5-full",
  "prompt": "1girl, outdoors, cinematic lighting",
  "size": "832x1216",
  "n": 2,
  "response_format": "b64_json",
  "novelai": {
    "undesired_content": "lowres, blurry, text, watermark",
    "seed": 123456789,
    "steps": 28,
    "sampler": "k_dpmpp_2m",
    "cfg_scale": 5.0,
    "cfg_rescale": 0.0,
    "noise_schedule": "karras",
    "smea": false,
    "smea_dyn": false,
    "quality_tags": true,
    "uc_preset": 0
  }
}
```

对应的 curl：

```bash
curl https://api.example.com/v1/images/generations \
  -H 'Authorization: Bearer sk-sub2api-example' \
  -H 'Content-Type: application/json' \
  -d '{
    "model": "nai-diffusion-4-5-full",
    "prompt": "1girl, outdoors, cinematic lighting",
    "size": "832x1216",
    "n": 1,
    "response_format": "b64_json",
    "novelai": {
      "undesired_content": "lowres, blurry, text",
      "steps": 28,
      "sampler": "k_dpmpp_2m"
    }
  }'
```

### 字段

| 字段 | 类型 | 默认值 | 约束 |
| --- | --- | --- | --- |
| `model` | string | `nai-diffusion-4-5-full` | 必须是管理端模型白名单中的 NovelAI 图片模型 |
| `prompt` | string | 无 | 必填，正向提示词 |
| `size` | string | `832x1216` | `WIDTHxHEIGHT`；宽高至少 64、为 64 的倍数，单边不超过 2048 且总像素不超过 3,145,728；`infill` 时忽略此字段并使用模板图尺寸 |
| `n` | integer | `1` | 1 到 8 |
| `response_format` | string | `b64_json` | 只支持 `b64_json` |
| `novelai` | object | `{}` | NovelAI 原生扩展参数；未知字段会返回 400 |

`novelai` 参数：

| 字段 | 类型 | 约束或说明 |
| --- | --- | --- |
| `negative_prompt` | string | 反向提示词，转为上游 `negative_prompt` |
| `undesired_content` | string | `negative_prompt` 的兼容别名；二者不能同时出现 |
| `action` | string | `generate`、`img2img` 或 `infill`，默认 `generate` |
| `image` | string | 图生图/局部重绘的源图；data URL 或纯 base64 |
| `mask` | string | `infill` 必填；白色区域重绘、黑色区域保留 |
| `strength` | number | 图生图强度，0 到 1，默认 0.7 |
| `noise` | number | 图生图额外噪声，0 到 1，默认 0 |
| `inpaint_img2img_strength` | number | 局部重绘强度，0 到 1，默认 1 |
| `references` | array | V4.5 Precise Reference，最多 5 张；详见下表 |
| `seed` | integer | 0 到 4,294,967,295 |
| `steps` | integer | 1 到 50，默认 23 |
| `sampler` | string | `k_euler`、`k_euler_ancestral`、`k_dpmpp_2s_ancestral`、`k_dpmpp_2m`、`k_dpmpp_sde` 或 `ddim_v3` |
| `cfg_scale` | number | 0 到 20，默认 5.0 |
| `cfg_rescale` | number | 0 到 1，默认 0 |
| `noise_schedule` | string | `native`、`karras`、`exponential` 或 `polyexponential` |
| `smea` | boolean | 是否启用 SMEA |
| `smea_dyn` | boolean | 动态 SMEA；为 `true` 时 `smea` 也必须为 `true` |
| `quality_tags` | boolean | 是否添加质量标签，默认 `true` |
| `uc_preset` | integer | 0 到 4 |
| `characters` | array | V4/V4.5 多角色信息，最多 6 项；详见下表 |

图生图示例：

```json
{
  "model": "nai-diffusion-4-5-full",
  "prompt": "same character, winter coat, snowy street",
  "size": "832x1216",
  "novelai": {
    "action": "img2img",
    "image": "data:image/png;base64,iVBORw0KGgo...",
    "strength": 0.7,
    "noise": 0
  }
}
```

局部重绘示例：

```json
{
  "model": "nai-diffusion-4-5-full",
  "prompt": "replace the sky with sunset clouds",
  "novelai": {
    "action": "infill",
    "image": "data:image/webp;base64,UklGR...",
    "mask": "data:image/png;base64,iVBORw0KGgo...",
    "inpaint_img2img_strength": 0.65
  }
}
```

`infill` 不允许另行指定输出尺寸。服务端始终使用 `image` 的原始宽高并忽略请求中的 `size`；`image` 与 `mask` 的宽高必须完全相同，且模板图本身必须满足 64 倍数、单边 2048 和总像素 3,145,728 的输出限制。遮罩先缩小至模板宽高的 `1/8` 并按官方阈值二值化，再恢复到模板原尺寸后发送给 NovelAI。上游 `add_original_image` 固定为 `false`；生成完成后，服务端使用经过扩张和羽化的遮罩把未重绘区域与原图合成，行为与 NovelAI 当前网页一致。

输入图支持 PNG、JPEG、WebP。单图最多 10 MB、单边最多 8192 像素、最多约 16.8 M 像素；源图、遮罩和参考图解码后的总大小最多 32 MB，整个 JSON 请求体最多 48 MB。

`novelai.references[]` 参数：

| 字段 | 类型 | 约束或说明 |
| --- | --- | --- |
| `image` | string | 必填；data URL 或纯 base64 图片 |
| `description` | string | `character`、`style` 或 `character&style`，默认 `character&style` |
| `strength` | number | 0 到 1，默认 1 |
| `fidelity` | number | 0 到 1，默认 1；上游 secondary strength 为 `1 - fidelity` |
| `information_extracted` | number | 0 到 1，默认 1 |

Precise Reference 示例：

```json
{
  "model": "nai-diffusion-4-5-full",
  "prompt": "the referenced character reading in a library",
  "novelai": {
    "references": [
      {
        "image": "data:image/jpeg;base64,/9j/4AAQ...",
        "description": "character",
        "strength": 0.8,
        "fidelity": 0.7
      }
    ]
  }
}
```

Precise Reference 只对 `nai-diffusion-4-5-*` 模型开放。服务端会根据原图比例选择最接近的 `1024x1536`、`1536x1024` 或 `1472x1472` 画布，等比缩放并用黑色补边，再映射为 NovelAI 的 `director_reference_*` 字段。

`novelai.characters[]` 参数：

| 字段 | 类型 | 约束或说明 |
| --- | --- | --- |
| `gender` | string | 可选：`girl`、`boy` 或 `other`；服务端会将它作为官方性别标签放在角色正向提示词开头 |
| `prompt` | string | 角色正向提示词；`gender` 与 `prompt` 至少填写一项 |
| `negative_prompt` | string | 仅针对该角色的反向提示词 |
| `center` | object | 可选定位，`x`、`y` 都是 0 到 1；未提供时使用中心点并让 AI 决定位置 |

例如：

```json
{
  "model": "nai-diffusion-4-5-full",
  "prompt": "1girl, 1boy, outdoors, side-by-side",
  "novelai": {
    "negative_prompt": "lowres, blurry, text",
    "characters": [
      {
        "gender": "girl",
        "prompt": "purple hair, green eyes, red dress",
        "negative_prompt": "blonde hair"
      },
      {
        "gender": "boy",
        "prompt": "short black hair, black jacket",
        "negative_prompt": "hat",
        "center": { "x": 0.75, "y": 0.5 }
      }
    ]
  }
}
```

NovelAI 官方图片 API 没有单独的 `gender` 枚举字段。官方网页同样把选择结果转换为角色提示词中的 `girl`、`boy`、`other` 标签；人数标签如 `2girls` 应放在全局 `prompt`。服务端会将 `characters` 转为官方 `v4_prompt.caption.char_captions` 和 `v4_negative_prompt.caption.char_captions`，并为正反向角色提示词写入相同的 `centers`。

当前支持的模型：

```text
nai-diffusion-4-5-full
nai-diffusion-4-5-curated
nai-diffusion-4-full
nai-diffusion-4-curated-preview
nai-diffusion-3
nai-diffusion-furry-3
```

接口支持 JSON 文生图、图生图、局部重绘和 Precise Reference；不支持 multipart edits、URL 响应或流式返回。

## 响应

NovelAI 原生接口返回 ZIP。网关会限制 ZIP 及其中每张图片的大小、验证文件名与真实 PNG/WebP 类型，然后转换为统一 JSON：

```json
{
  "created": 1785715200,
  "data": [
    {
      "b64_json": "iVBORw0KGgoAAA..."
    }
  ]
}
```

`data` 的实际长度用于最终计费。上游少返回图片时不会按请求的 `n` 多扣费。

## Anlas 计费

每个 NovelAI 分组配置 `novelai_price_per_anlas`（每 Anlas 单价）和 `novelai_base_fee`（基础收费）。最终扣费公式为：

```text
实际 Anlas × 分组每-Anlas 单价 × 分组倍率 + 基础收费
```

基础收费按每次成功请求收取一次，不乘分组倍率。每 Anlas 单价和基础收费均可填写 `0`。NovelAI 不使用图片独立倍率，也不读取通用 `image_price_1k/2k/4k` 或渠道图片价格。

实际 Anlas 根据成功请求的参数和实际返回图片数计算：

```text
area = width × height
base = ceil(2.951823174884865e-6 × area
            + 5.753298233447344e-7 × area × steps)

单张 Anlas = max(ceil(base × SMEA 倍率 × 强度), 2)
SMEA 倍率：普通 1.0，SMEA 1.2，SMEA Dyn 1.4
文生图强度按 1 计算；图生图和局部重绘使用各自的 strength
实际 Anlas = 单张 Anlas × 计费图片数 + 5 × Precise Reference 数量 × 输出图片数
```

账号测试保存的订阅快照显示账号具有未过期的 Opus（tier 3）订阅，且请求不超过 1,048,576 像素、steps 不超过 28 时，第一张图片不计 Anlas。因此单张请求可能是合法的 `0 Anlas`，但仍会收取配置的基础收费。Precise Reference 会取消这一免费首张规则，并按每张参考图、每张输出额外增加 5 Anlas。最终结算继续沿用“先扣有效订阅套餐，再扣普通余额”的统一顺序。

## 上游错误与账号状态

| NovelAI 状态 | 网关行为 |
| --- | --- |
| 401 / 403 | 标记账号认证异常并切换账号 |
| 402 | 账号冷却 10 分钟并切换账号 |
| 429 | 账号冷却 1 分钟并切换账号 |
| 5xx | 不标记永久错误，直接切换账号 |
| 其他 4xx | 作为请求错误返回，不盲目重试其他账号 |

日志会保留状态码、账号 ID、请求 ID 和清洗后的错误信息，不记录 NovelAI Token。

## 代码阅读入口

- REST JSON 解析与统一请求结构：`backend/internal/service/openai_images.go`
- NovelAI 校验、原生 JSON 转换、ZIP 解包和错误策略：`backend/internal/service/novelai_images.go`
- 网关 REST 路由：`backend/internal/server/routes/gateway.go`
- Anlas 计算与分组计费：`backend/internal/service/novelai_images.go`、`backend/internal/service/billing_service.go`
- 管理员只读账号测试：`backend/internal/service/account_test_service_novelai.go`
- Mock 覆盖：`backend/internal/service/novelai_images_test.go`
- 管理端分组表单：`frontend/src/views/admin/GroupsView.vue`

这些测试使用内存中的 HTTP stub 和 ZIP，不访问 NovelAI、生产数据库或生产站点。
