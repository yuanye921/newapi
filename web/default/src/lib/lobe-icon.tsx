/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
/**
 * LobeHub Icon Loader
 * Dynamically load and render icons from @lobehub/icons
 *
 * Supports:
 * - Basic: "OpenAI", "OpenAI.Color"
 * - Chained properties: "OpenAI.Avatar.type={'platform'}"
 * - Size parameter: getLobeIcon("OpenAI", 20)
 */
import * as LobeIcons from '@lobehub/icons'

/**
 * Parse a property value from string to appropriate type
 * @param raw - Raw string value
 * @returns Parsed value (boolean, number, or string)
 */
function parseValue(raw: string | undefined | null): string | number | boolean {
  if (raw == null) return true

  let v = String(raw).trim()

  // Remove curly braces
  if (v.startsWith('{') && v.endsWith('}')) {
    v = v.slice(1, -1).trim()
  }

  // Remove quotes
  if (
    (v.startsWith('"') && v.endsWith('"')) ||
    (v.startsWith("'") && v.endsWith("'"))
  ) {
    return v.slice(1, -1)
  }

  // Boolean
  if (v === 'true') return true
  if (v === 'false') return false

  // Number
  if (/^-?\d+(?:\.\d+)?$/.test(v)) return Number(v)

  // Return as string
  return v
}

/**
 * Get LobeHub icon component by name
 * @param iconName - Icon name/description (e.g., "OpenAI", "OpenAI.Color", "Claude.Avatar")
 * @param size - Icon size (default: 20)
 * @returns Icon component or fallback
 *
 * @example
 * getLobeIcon("OpenAI", 24)
 * getLobeIcon("OpenAI.Color", 20)
 * getLobeIcon("Claude.Avatar.type={'platform'}", 32)
 */
export function getLobeIcon(
  iconName: string | undefined | null,
  size: number = 20
): React.ReactNode {
  if (!iconName || typeof iconName !== 'string') {
    return (
      <div
        className='bg-muted text-muted-foreground flex items-center justify-center rounded-full text-xs font-medium'
        style={{ width: size, height: size }}
      >
        ?
      </div>
    )
  }

  const trimmedName = iconName.trim()
  if (!trimmedName) {
    return (
      <div
        className='bg-muted text-muted-foreground flex items-center justify-center rounded-full text-xs font-medium'
        style={{ width: size, height: size }}
      >
        ?
      </div>
    )
  }

  // Parse component path and chained properties
  const segments = trimmedName.split('.')
  const baseKey = segments[0]
  const BaseIcon = (LobeIcons as Record<string, unknown>)[baseKey] as
    | Record<string, unknown>
    | undefined

  let IconComponent: React.ComponentType<Record<string, unknown>> | undefined
  let propStartIndex: number

  if (BaseIcon && segments.length > 1 && BaseIcon[segments[1]]) {
    IconComponent = BaseIcon[segments[1]] as React.ComponentType<
      Record<string, unknown>
    >
    propStartIndex = 2
  } else {
    IconComponent = (LobeIcons as Record<string, unknown>)[baseKey] as
      | React.ComponentType<Record<string, unknown>>
      | undefined
    propStartIndex = segments.length > 1 && /^[A-Z]/.test(segments[1]) ? 2 : 1
  }

  // Fallback if icon not found
  if (
    !IconComponent ||
    (typeof IconComponent !== 'function' && typeof IconComponent !== 'object')
  ) {
    const firstLetter = trimmedName.charAt(0).toUpperCase()
    return (
      <div
        className='bg-muted text-muted-foreground flex items-center justify-center rounded-full text-xs font-medium'
        style={{ width: size, height: size }}
      >
        {firstLetter}
      </div>
    )
  }

  // Parse chained properties (e.g., "type={'platform'}", "shape='square'")
  const props: Record<string, string | number | boolean> = {}

  for (let i = propStartIndex; i < segments.length; i++) {
    const seg = segments[i]
    if (!seg) continue

    const eqIdx = seg.indexOf('=')
    if (eqIdx === -1) {
      props[seg.trim()] = true
      continue
    }

    const key = seg.slice(0, eqIdx).trim()
    const valRaw = seg.slice(eqIdx + 1).trim()
    props[key] = parseValue(valRaw)
  }

  // Set size if not explicitly specified in the string
  if (props.size == null && size != null) {
    props.size = size
  }

  return <IconComponent {...props} />
}

export interface ResolvedModelProvider {
  icon: string
  label: string
  vendorName: string
  vendorIcon: string
}

/**
 * Infer provider & LobeHub icon key from a model ID when explicit DB metadata is absent.
 */
export function resolveModelProvider(
  modelName: string | undefined | null
): ResolvedModelProvider | null {
  if (!modelName) return null
  const model = modelName.toLowerCase().trim()
  if (!model) return null

  const hasAny = (keywords: string[]) =>
    keywords.some((keyword) => model.includes(keyword))

  if (hasAny(['nano-banana', 'nanobanana'])) {
    return {
      icon: 'NanoBanana.Color',
      label: 'NanoBanana',
      vendorName: 'Google',
      vendorIcon: 'Gemini.Color',
    }
  }
  if (hasAny(['minimax', 'abab', 'hailuo'])) {
    return {
      icon: 'Minimax.Color',
      label: 'MiniMax',
      vendorName: 'MiniMax',
      vendorIcon: 'Minimax.Color',
    }
  }
  if (hasAny(['mimo-', 'mimo_', 'xiaomi'])) {
    return {
      icon: 'XiaomiMiMo',
      label: 'MiMo',
      vendorName: '小米',
      vendorIcon: 'XiaomiMiMo',
    }
  }
  if (hasAny(['seedream', 'seedance', 'sd-2.', 'doubao', 'volcengine'])) {
    return {
      icon: 'Doubao.Color',
      label: 'Doubao',
      vendorName: '字节跳动',
      vendorIcon: 'Doubao.Color',
    }
  }
  if (hasAny(['suno', 'chirp-'])) {
    return {
      icon: 'Suno',
      label: 'Suno',
      vendorName: 'Suno',
      vendorIcon: 'Suno',
    }
  }
  if (hasAny(['jimeng'])) {
    return {
      icon: 'Jimeng.Color',
      label: 'Jimeng',
      vendorName: '即梦',
      vendorIcon: 'Jimeng.Color',
    }
  }
  if (hasAny(['kling'])) {
    return {
      icon: 'Kling.Color',
      label: 'Kling',
      vendorName: '快手',
      vendorIcon: 'Kling.Color',
    }
  }
  if (hasAny(['vidu'])) {
    return {
      icon: 'Vidu',
      label: 'Vidu',
      vendorName: 'Vidu',
      vendorIcon: 'Vidu',
    }
  }
  if (
    hasAny([
      'gpt-',
      'chatgpt-',
      'text-embedding-',
      'omni-moderation',
      'dall-e',
      'whisper',
      'tts-',
    ]) ||
    /\bo[134](?:-|$)/.test(model)
  ) {
    return {
      icon: 'OpenAI.Color',
      label: 'OpenAI',
      vendorName: 'OpenAI',
      vendorIcon: 'OpenAI',
    }
  }
  if (hasAny(['claude-', 'anthropic'])) {
    return {
      icon: 'Claude.Color',
      label: 'Claude',
      vendorName: 'Anthropic',
      vendorIcon: 'Claude.Color',
    }
  }
  if (hasAny(['gemini-', 'gemma-', 'learnlm-'])) {
    return {
      icon: 'Gemini.Color',
      label: 'Gemini',
      vendorName: 'Google',
      vendorIcon: 'Gemini.Color',
    }
  }
  if (hasAny(['grok-', 'xai-'])) {
    return {
      icon: 'Grok.Color',
      label: 'Grok',
      vendorName: 'xAI',
      vendorIcon: 'XAI',
    }
  }
  if (hasAny(['deepseek-'])) {
    return {
      icon: 'DeepSeek.Color',
      label: 'DeepSeek',
      vendorName: 'DeepSeek',
      vendorIcon: 'DeepSeek.Color',
    }
  }
  if (hasAny(['qwen', 'qwq-'])) {
    return {
      icon: 'Qwen.Color',
      label: 'Qwen',
      vendorName: '阿里巴巴',
      vendorIcon: 'Qwen.Color',
    }
  }
  if (hasAny(['moonshot-', 'kimi-'])) {
    return {
      icon: 'Moonshot.Color',
      label: 'Moonshot',
      vendorName: 'Moonshot',
      vendorIcon: 'Moonshot',
    }
  }
  if (hasAny(['glm-', 'chatglm', 'cogview', 'cogvideo'])) {
    return {
      icon: 'Zhipu.Color',
      label: 'Zhipu',
      vendorName: '智谱',
      vendorIcon: 'Zhipu.Color',
    }
  }
  if (hasAny(['ernie'])) {
    return {
      icon: 'Wenxin.Color',
      label: 'Baidu',
      vendorName: '百度',
      vendorIcon: 'Wenxin.Color',
    }
  }
  if (hasAny(['spark'])) {
    return {
      icon: 'Spark.Color',
      label: 'iFlyTek',
      vendorName: '讯飞',
      vendorIcon: 'Spark.Color',
    }
  }
  if (hasAny(['hunyuan'])) {
    return {
      icon: 'Hunyuan.Color',
      label: 'Tencent',
      vendorName: '腾讯',
      vendorIcon: 'Hunyuan.Color',
    }
  }
  if (hasAny(['baichuan'])) {
    return {
      icon: 'Baichuan.Color',
      label: 'Baichuan',
      vendorName: '百川',
      vendorIcon: 'Baichuan.Color',
    }
  }
  if (hasAny(['internlm'])) {
    return {
      icon: 'InternLM.Color',
      label: 'InternLM',
      vendorName: '书生浦语',
      vendorIcon: 'InternLM.Color',
    }
  }
  if (hasAny(['step-'])) {
    return {
      icon: 'Stepfun.Color',
      label: 'StepFun',
      vendorName: '阶跃星辰',
      vendorIcon: 'Stepfun.Color',
    }
  }
  if (hasAny(['01-ai', 'yi-'])) {
    return {
      icon: 'Yi.Color',
      label: 'Yi',
      vendorName: '零一万物',
      vendorIcon: 'Yi.Color',
    }
  }
  if (hasAny(['mistral-', 'mixtral-'])) {
    return {
      icon: 'Mistral.Color',
      label: 'Mistral',
      vendorName: 'Mistral',
      vendorIcon: 'Mistral.Color',
    }
  }
  if (hasAny(['llama-', 'meta-'])) {
    return {
      icon: 'Meta.Color',
      label: 'Meta',
      vendorName: 'Meta',
      vendorIcon: 'Ollama',
    }
  }
  if (hasAny(['command-', 'cohere-'])) {
    return {
      icon: 'Cohere.Color',
      label: 'Cohere',
      vendorName: 'Cohere',
      vendorIcon: 'Cohere.Color',
    }
  }
  if (hasAny(['midjourney', 'mj_'])) {
    return {
      icon: 'Midjourney',
      label: 'Midjourney',
      vendorName: 'Midjourney',
      vendorIcon: 'Midjourney',
    }
  }
  if (hasAny(['flux'])) {
    return {
      icon: 'Flux',
      label: 'Flux',
      vendorName: 'Flux',
      vendorIcon: 'Flux',
    }
  }

  return null
}
