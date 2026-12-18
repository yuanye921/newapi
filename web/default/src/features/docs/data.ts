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
import type { TFunction } from 'i18next'

export type ChannelCategoryId =
  | 'gemini'
  | 'claude'
  | 'gpt'
  | 'openrouter'
  | 'domestic'
  | 'multimodal'

export type AccentTone =
  | 'cyan'
  | 'violet'
  | 'amber'
  | 'indigo'
  | 'emerald'
  | 'rose'

export interface ChannelItem {
  id: string
  tag: string
  searchKeyword: string
  name: string
  billing: string
  stars: number
  models: string
  summary: string
  caveat?: string
  highlight?: string
}

export interface ChannelCategory {
  id: ChannelCategoryId
  tabLabel: string
  title: string
  subtitle: string
  accent: AccentTone
  warningBanner?: string
  items: ChannelItem[]
}

export type ErrorSide = '4xx' | '5xx'

export interface ErrorCodeItem {
  code: string
  side: ErrorSide
  title: string
  cause: string
  fix: string
}

export function getChannelCategories(t: TFunction): ChannelCategory[] {
  return [
    {
      id: 'gemini',
      tabLabel: t('Gemini Series'),
      title: t('Gemini Series · Recommended Daily Driver'),
      subtitle: t(
        'Balanced comprehension, long context window, and rich channel tiers from flagship pay-as-you-go to ultra-low-cost backups.'
      ),
      accent: 'cyan',
      items: [
        {
          id: 'gemini-enterprise',
          tag: '[enterprise]',
          searchKeyword: '[enterprise]',
          name: t('Google Gemini Enterprise · Beginner Pick'),
          billing: t('Per Request'),
          stars: 5,
          models:
            'gemini-2.5-pro / 3.1-pro / 3.8-flash / gemini-4 (*-search)',
          highlight: t('Beginner Pick'),
          summary: t(
            'Current beginner mainstay for Gemini. Relatively stable, comprehensive model coverage (including -search web variants), and well-balanced intelligence and price.'
          ),
          caveat: t(
            'Does NOT support multimodal / image reading. For pure RP stories, pick the non-search model ID so live web search does not break character.'
          ),
        },
        {
          id: 'gemini-pla',
          tag: '[pla]',
          searchKeyword: '[pla]',
          name: t('Google Playground · Value & Vision Pick'),
          billing: t('Per Request'),
          stars: 5,
          models:
            'gemini-3.8-flash / gemini-4-argon, carbon, hydrogen, neon (*-search)',
          highlight: t('Supports Vision'),
          summary: t(
            'Top value pick on Google official Playground billed per request. Supports multimodal image reading and optional -search web grounding.'
          ),
          caveat: t(
            'Different models under [pla] sit in different per-request price tiers (3.8-flash and 4-hydrogen are budget picks, while 4-argon, 4-neon, and 4-carbon are priced higher); since rates may adjust over time, check Model Square for live prices before picking.'
          ),
        },
        {
          id: 'gemini-anti',
          tag: '[anti量] / [anti特价]',
          searchKeyword: '[anti',
          name: t('Antigravity High-Quality · High-Cache & No-Cache Tiers'),
          billing: t('Token-based'),
          stars: 4,
          models: 'gemini-4-carbon / gemini-4-neon / gemini-4-hydrogen',
          highlight: t('High Cache vs. Low Base'),
          summary: t(
            'Antigravity high-quality token route with strong reasoning and prose, offered in two tiers: [anti量] has a higher base rate with high-hit prompt cache discounts, while [anti特价] offers a lower base rate with no upstream caching (the displayed cache price is not triggered; all input bills at full rate).'
          ),
          caveat: t(
            'Rough selection reference: around 20K–25K context is a general crossover guide—shorter chats or fresh saves usually cost less on [anti特价], while sustained longer-context sessions often benefit from [anti量] cache hits. However, this is not absolute: different client frontends, reply/thinking content length, and pause intervals (cache TTL expiration) all affect actual costs, so always refer to real usage logs.'
          ),
        },
        {
          id: 'gemini-official-v',
          tag: '[官V]',
          searchKeyword: '[官V]',
          name: t('Vertex AI Official Direct'),
          billing: t('Token-based'),
          stars: 4,
          models:
            'gemini-3.1-pro-preview / gemini-3.5~3.8-flash / gemini-4-argon, carbon, hydrogen',
          summary: t(
            'Official forward channel via Google Cloud Vertex AI. Authentic upstream output feels great when running smoothly, with comprehensive model coverage.'
          ),
          caveat: t(
            'Pricing is relatively high and stability is moderate; keep [enterprise] or [pla] handy if it fluctuates.'
          ),
        },
        {
          id: 'gemini-official-a',
          tag: '[官A]',
          searchKeyword: '[官A]gemini',
          name: t('AI Studio Official Direct'),
          billing: t('Token-based'),
          stars: 4,
          models:
            'gemini-3.8-flash / gemini-4-argon, carbon, hydrogen, neon',
          summary: t(
            'Official Google AI Studio forward channel in the same top quality tier as Vertex ([官V]), delivering authentic high-grade output.'
          ),
          caveat: t(
            'Stability is moderate, stock runs out easily, and rates fluctuate noticeably with upstream market supply.'
          ),
        },
        {
          id: 'gemini-ais-rev',
          tag: '[ais逆]',
          searchKeyword: '[ais逆]',
          name: t('AI Studio Reverse · Value Token Tier'),
          billing: t('Token-based'),
          stars: 4,
          models:
            'gemini-3.1-pro-preview / 3.8-flash / gemini-4-argon, carbon, hydrogen, neon',
          highlight: t('Great Token Value'),
          summary: t(
            'AI Studio reverse token-metered channel supporting both Gemini and OpenAI endpoints, offering a much more economical token rate than forward routes.'
          ),
          caveat: t(
            'Reverse pool stability can vary during peak hours—keep [enterprise] or [pla] ready as a fallback.'
          ),
        },
        {
          id: 'gemini-web-rev',
          tag: '[官逆]',
          searchKeyword: '[官逆]',
          name: t('Official Web Reverse Channel'),
          billing: t('Per Request'),
          stars: 3,
          models: 'gemini-3.1-pro / gemini-3.6~3.8-flash / gemini-4-argon',
          summary: t(
            'Reverse channel from the official Gemini web app at a low per-request flat fee, friendly for casual chatting.'
          ),
          caveat: t(
            'Reasoning depth is average due to web-app wrapper constraints; switch to higher-tier channels for intricate worldbooks.'
          ),
        },
        {
          id: 'gemini-ver-per',
          tag: '[ver次]',
          searchKeyword: '[ver次]',
          name: t('Vertex Express Ultra-Budget Backup'),
          billing: t('Per Request'),
          stars: 3,
          models:
            'gemini-3.1-pro-preview / gemini-3.5~3.8-flash / gemini-4-neon',
          summary: t(
            'Vertex AI Express Mode per-request channel at rock-bottom cost—calls the native API endpoint without web-wrapper dumbing down, suitable for low-cost testing.'
          ),
          caveat: t(
            'Very unstable—whether it works at any given moment depends purely on luck! Enjoy it when it responds, and switch back to your main route whenever it fails.'
          ),
        },
      ],
    },
    {
      id: 'claude',
      tabLabel: t('Claude Series'),
      title: t('Claude Series · Nuanced Prose & Emotional Depth'),
      subtitle: t(
        'Top pick for delicate literary texture, character nuance, and immersive roleplay across AWS, CC, and cost-effective tiers.'
      ),
      accent: 'amber',
      items: [
        {
          id: 'claude-maxcc',
          tag: '[按量MAXCC]',
          searchKeyword: '[按量MAXCC]',
          name: t('Balanced All-Rounder Flagship'),
          billing: t('Token-based'),
          stars: 5,
          models:
            'claude-fable-5~5-2 / opus-4-5~5-5 / sonnet-4-6~5-5 (*-thinking)',
          highlight: t('Best Balance'),
          summary: t(
            'Slightly less ornate than AWS, yet strikes an ideal balance across intelligence, prose quality, account pool size, and price.'
          ),
          caveat: t(
            'Rates and stock follow market supply; check Model Square availability before starting a marathon session.'
          ),
        },
        {
          id: 'claude-special-cc',
          tag: '[按量CC特价]',
          searchKeyword: '[按量CC特价]',
          name: t('Discount CC Value Tier'),
          billing: t('Token-based'),
          stars: 4,
          models: 'claude-fable-5 / opus-4-6~5-5 / sonnet-4-6~5-5',
          summary: t(
            'Shares the CC route at a noticeably lower token rate for players wanting a taste of CC on a leaner budget.'
          ),
          caveat: t(
            'Smaller account pool with slightly lower peak stability; some accounts carry anti-ban system prompts that may subtly affect style—pick [按量MAXCC] if sensitive.'
          ),
        },
        {
          id: 'claude-aws-rev',
          tag: '[aws逆]',
          searchKeyword: '[aws逆]',
          name: t('Affordable Per-Call AWS Reverse'),
          billing: t('Per Request'),
          stars: 4,
          models: 'claude-opus-4-6 / 4-7 / 4-8 / 5',
          summary: t(
            'Reverse per-request channel on the AWS route at an affordable flat fee, letting you enjoy Claude Opus reasoning without watching the token meter.'
          ),
        },
        {
          id: 'claude-cursor',
          tag: '[cursor]',
          searchKeyword: '[cursor]',
          name: t('Smart Budget Claude'),
          billing: t('Token-based'),
          stars: 4,
          models: 'claude-opus-5, 5-5 / claude-sonnet-5, 5-5',
          summary: t(
            'Sharper wit than [kiro] within the budget Claude bracket—ideal when saving quota without sacrificing too much intelligence.'
          ),
          caveat: t(
            'Slightly less stable than premium tiers and capped around a 200K context window; summarize or start a fresh save on ultra-long chats.'
          ),
        },
        {
          id: 'claude-official-enterprise',
          tag: '[官A] / [企业直连]',
          searchKeyword: '[官A]claude',
          name: t(
            'Anthropic 1P Official & Enterprise Cloud Direct · Top-Tier Backup'
          ),
          billing: t('Token-based'),
          stars: 4,
          models:
            'claude-fable-5-2 / claude-opus-4-6, 5, 5-5 / claude-sonnet-5-5',
          highlight: t('Premium Backup'),
          summary: t(
            '[官A] routes directly through Anthropic’s first-party official API while [企业直连] connects via enterprise-grade AWS Bedrock—both support Anthropic and OpenAI endpoints, native 1M context, and prompt-cache discounts with zero injected system prompts, making them pure top-tier backup routes alongside [or] for quality-focused players.'
          ),
          caveat: t(
            'Currently the two most expensive routes in the entire Claude lineup, and upstream risk controls mean supply could be cut off at any time without notice—avoid relying on them as your sole daily driver and stick with [按量MAXCC] for regular marathons.'
          ),
        },
        {
          id: 'claude-thin-rev',
          tag: '[薄甲逆] / [薄逆量]',
          searchKeyword: '[薄',
          name: t('Relaxed Reverse · Per-Call & Token Tiers'),
          billing: t('Per Request / Token'),
          stars: 3,
          models:
            'claude-opus-4-5~5-5 / claude-sonnet-4-5, 4-6 (*-thinking)',
          summary: t(
            'Same relaxed-guardrail reverse source offered in two billing options: [薄甲逆] (billed per request, worry-free for long text) and [薄逆量] (token-metered, cheaper for shorter chats).'
          ),
          caveat: t(
            'Recent performance has slipped compared to before; keep it as a secondary option and prioritize [按量MAXCC] or [按量CC特价] for core stories.'
          ),
        },
        {
          id: 'claude-aws',
          tag: '[aws]',
          searchKeyword: '[aws]claude',
          name: t('AWS Bedrock Boutique T0 Prose'),
          billing: t('Token-based'),
          stars: 3,
          models:
            'claude-fable-5~5-2 / claude-opus-4-6~5-5 / claude-sonnet-4-6~5-5',
          highlight: t('Empty-Reply Comp.'),
          summary: t(
            'Official AWS Bedrock forward route supporting both OpenAI and Anthropic endpoints. First-tier literary delicacy, with empty-reply compensation enabled on core Opus and Fable models.'
          ),
          caveat: t(
            'Not recommended as a daily driver: upstream supply is very unstable and pricing sits in the premium bracket—enjoy it when in stock, and rely on [按量MAXCC] or [按量CC特价] for regular play.'
          ),
        },
        {
          id: 'claude-kiro',
          tag: '[kiro]',
          searchKeyword: '[kiro]',
          name: t('Entry-Level Ultracheap Claude'),
          billing: t('Token-based'),
          stars: 3,
          models: 'claude-fable-5 / opus-4-6~5-5 / sonnet-4-6, 5',
          summary: t(
            'Lowest token rates among all Claude prefixes, friendly for tight budgets and light everyday scenes.'
          ),
          caveat: t(
            'Complex plot tracking is noticeably softer than [cursor] or CC/AWS; move up a tier for intricate multi-character drama.'
          ),
        },
      ],
    },
    {
      id: 'gpt',
      tabLabel: t('GPT Series'),
      title: t('OpenAI / GPT Series · Plot Architect & Workhorse'),
      subtitle: t(
        'Fast logic, 1M+ ultra-long setting comprehension, outline planning, and productivity tasks across three price-performance tiers.'
      ),
      accent: 'violet',
      items: [
        {
          id: 'gpt-az',
          tag: '[AZ]',
          searchKeyword: '[AZ]gpt',
          name: t('Microsoft Azure Enterprise Direct'),
          billing: t('Token / Dynamic'),
          stars: 5,
          models: '[AZ]gpt-5.6-sol, terra / [AZ]gpt-6 ~ 6.2 astra, sol, terra',
          highlight: t('Enterprise Grade'),
          summary: t(
            'Official Microsoft Azure OpenAI forward channel delivering top-tier reliability, clean latency, and uncompromised reasoning quality.'
          ),
          caveat: t(
            'Highest pricing in the GPT lineup; best reserved for mission-critical workloads or users prioritizing rock-solid uptime.'
          ),
        },
        {
          id: 'gpt-standard',
          tag: 'gpt-*',
          searchKeyword: 'gpt-6',
          name: t('Unprefixed Standard Mainline GPT'),
          billing: t('Dynamic Tiered'),
          stars: 4,
          models: 'gpt-5.6-sol, terra / gpt-6 ~ 6.2 astra, sol',
          summary: t(
            'Standard mainline GPT models with 2-tier context pricing. Excels at digesting massive worldbooks, untangling character relationships, summarizing long logs, and daily work.'
          ),
          caveat: t(
            'Not specifically tuned for romantic RP—can occasionally read like an overly earnest screenwriter compared to Claude.'
          ),
        },
        {
          id: 'gpt-special',
          tag: '[特价]',
          searchKeyword: '[特价]gpt',
          name: t('Codex Ephemeral Pool Super-Saver'),
          billing: t('Dynamic Tiered'),
          stars: 4,
          models: '[特价]gpt-5.6-sol / [特价]gpt-6 ~ 6.2 astra, sol, terra',
          highlight: t('Extreme Value'),
          summary: t(
            'Powered by a daily-rotated Codex account pool at a tiny fraction of standard prices while maintaining solid day-to-day stability.'
          ),
          caveat: t(
            'Because accounts rotate daily, simply retry or fall back to unprefixed gpt-* if an occasional transient error appears.'
          ),
        },
      ],
    },
    {
      id: 'openrouter',
      tabLabel: t('OpenRouter [or]'),
      title: t(
        'OpenRouter Official Aggregator · High-Quality Backup & Gemma Pick'
      ),
      subtitle: t(
        'Official full-price pre-funded route built for rock-solid emergency fallback when AWS or Vertex goes down, plus vivid internet-savvy daily chat.'
      ),
      accent: 'indigo',
      items: [
        {
          id: 'openrouter-official',
          tag: '[or]',
          searchKeyword: '[or]',
          name: t(
            'OpenRouter Official Full-Price · Emergency Backup & Gemma Pick'
          ),
          billing: t('Token-based'),
          stars: 4,
          models:
            '[or]gemma-4-31b / [or]glm-5.2 / [or]claude-opus-4-6 / [or]gemini-4-argon',
          highlight: t('High Stability · Gemma Pick'),
          summary: t(
            'Official full-price pre-funded OpenRouter channel with strong stability—ideal for quality-focused players as an emergency backup whenever AWS or Vertex goes down. Currently curates a few popular RP models; highly recommending [or]gemma-4-31b for its vivid internet sense and natural daily chatting!'
          ),
          caveat: t(
            'Because it uses official full-price top-ups, rates are steep (with razor-thin margins for the webmaster TAT). Only a few popular RP models are connected for now—if you want any other models added, just let me know and I will hook them up.'
          ),
        },
      ],
    },
    {
      id: 'domestic',
      tabLabel: t('Domestic & Grok'),
      title: t('Domestic Flagships, Grok & Self-Hosted Pool'),
      subtitle: t(
        'All unprefixed domestic models connect directly to official upstreams: GLM shines brightest for RP, Grok brings bold chemistry, and other domestic models excel at work.'
      ),
      accent: 'emerald',
      items: [
        {
          id: 'domestic-glm',
          tag: 'glm-* / [or]glm',
          searchKeyword: 'glm',
          name: t(
            'Zhipu GLM · Official Direct & Overseas Uncensored 5.2 / 4-Series'
          ),
          billing: t('Token-based'),
          stars: 5,
          models:
            'glm-5.3, 5.3-flash, 5.4 / [or]glm-5.2 / [or特价]glm-5.2, 4.7, 4.6',
          highlight: t('Top Domestic RP · 5.2 Back'),
          summary: t(
            'Affectionately nicknamed “Hajike” by players and our top domestic RP pick! Unprefixed glm-5.3 / 5.4 connect directly to Zhipu official, while [or] and [or特价] bring back the beloved RP sweet-spot masterpiece glm-5.2 plus classic 4.6 / 4.7 via overseas carrier nodes with zero safety censorship.'
          ),
          caveat: t(
            'Full-price [or]glm-5.2 runs on high-precision FP8 for rich long-form RP, whereas [or特价] models use FP4 quantization (colloquially “dumbed-down”)—budget-friendly for casual daily chatting, not recommended for long text. On official direct 5.3/5.4, switch presets if long runs turn dense or repetitive.'
          ),
        },
        {
          id: 'domestic-grok',
          tag: 'grok-4.6 / 4.7',
          searchKeyword: 'grok-4',
          name: t('xAI Grok · Bold & Uninhibited Pacing'),
          billing: t('Token-based'),
          stars: 4,
          models: 'grok-4.6 / grok-4.7',
          highlight: t('High Freedom'),
          summary: t(
            'Supports both OpenAI Chat and Response endpoints. Famous for relaxed boundaries in romance, tension, and chaotic banter—proactively drives bold plots forward at a friendly price.'
          ),
          caveat: t(
            'Direct and fiery rather than delicate; may flatten subtle emotions or repeat phrasing in slow-burn literary stories.'
          ),
        },
        {
          id: 'domestic-work',
          tag: 'Official Direct',
          searchKeyword: 'deepseek',
          name: t('DeepSeek / Kimi / Qwen / MiniMax / MiMo'),
          billing: t('Token / Dynamic'),
          stars: 4,
          models:
            'deepseek-ai/DeepSeek-* / deepseek-v4 / Kimi-K3.1-Pro / Qwen4-Max / MiniMax-M4 / mimo-v2.6-pro',
          summary: t(
            'All unprefixed domestic models use official direct APIs (deepseek-ai/* connects to SiliconFlow official at 50% off official rates). Strong, fast, and reliable for coding, analysis, and office productivity.'
          ),
          caveat: t(
            'Compared with GLM, these models lean more formal and task-oriented, making them better suited for work or low-cost rerolling than emotional RP.'
          ),
        },
        {
          id: 'domestic-nv',
          tag: '[nv]',
          searchKeyword: '[nv]',
          name: t('NVIDIA Webmaster Self-Hosted Toy Pool'),
          billing: t('Per Request'),
          stars: 3,
          models:
            '[nv]glm-5.3-flash / [nv]kimi-k3.1-pro / [nv]minimax-m3.1-flash',
          summary: t(
            'Webmaster self-hosted account pool backed by NVIDIA endpoints at a symbolic ultra-low per-request rate.'
          ),
          caveat: t(
            'Whether it responds depends purely on luck and peak-hour queues—treat it as a fun freebie perk, never rely on it for main story saves.'
          ),
        },
      ],
    },
    {
      id: 'multimodal',
      tabLabel: t('Image & Multimodal'),
      title: t('Image, Music & Multimodal Models'),
      subtitle: t(
        'Dedicated creative generation models billed per call. Use only inside compatible drawing, music, or media plugins.'
      ),
      accent: 'rose',
      warningBanner: t(
        'Do NOT select these models as your text chat model in SillyTavern or regular chat clients (especially IDs marked “4k生图模型聊天勿用”)—they cannot hold text conversations and still bill per request.'
      ),
      items: [
        {
          id: 'mm-gpt-image',
          tag: 'gpt-image-*',
          searchKeyword: 'gpt-image',
          name: t('OpenAI GPT Image & [备用] Backup Line'),
          billing: t('Per Request'),
          stars: 4,
          models:
            'gpt-image-2 / 2.5 / 2.6 (flare, sunburst, -4k) / [备用]gpt-image-*',
          summary: t(
            'OpenAI image generation and editing family covering standard models, 4K high-resolution variants, and [备用] backup image routes (check live per-call rates in Model Square).'
          ),
        },
        {
          id: 'mm-jimeng-seedream',
          tag: 'jimeng / seedream',
          searchKeyword: 'seedream',
          name: t('Jimeng 4.5 & Seedream 5.0'),
          billing: t('Per Request'),
          stars: 4,
          models: 'jimeng-4.5 / seedream-5.0',
          summary: t(
            'Domestic creative drawing models with strong Chinese prompt adherence, well suited for character portraits, illustrations, and posters.'
          ),
        },
        {
          id: 'mm-grok-banana',
          tag: 'grok / banana',
          searchKeyword: 'nano-banana-2',
          name: t('Grok Imagine 2.0 & Nano Banana 2'),
          billing: t('Per Request'),
          stars: 4,
          models: 'grok-imagine-image-2.0 / nano-banana-2',
          summary: t(
            'Fast stylized image generation and visual editing models from the xAI and Google ecosystems.'
          ),
        },
        {
          id: 'mm-audio-media',
          tag: 'suno / sd-2.0',
          searchKeyword: 'suno_music',
          name: t('Suno Music & High-Tier Media'),
          billing: t('Per Request'),
          stars: 4,
          models: 'suno_music / sd-2.0-03',
          summary: t(
            'suno_music powers AI songwriting integrations (such as Owlpost). Note that high-tier media models like sd-2.0-03 carry a much higher per-call rate—check Model Square pricing and plugin settings before triggering.'
          ),
        },
      ],
    },
  ]
}

export function getErrorCodeItems(t: TFunction): ErrorCodeItem[] {
  return [
    {
      code: '400',
      side: '4xx',
      title: t('Bad Request / Safety Prompt Block'),
      cause: t(
        'Either invalid parameters / mismatched endpoint format, or an upstream input-safety block (most notably Gemini AIS routes flagging prompts for “sensitive words”—often unrelated to NSFW and triggered by ordinary words).'
      ),
      fix: t(
        'For parameter issues, check the full model ID (with brackets) and disable incompatible flags. For safety blocks, re-rolling without editing does nothing—modify or trim recent input text to isolate the trigger word, or switch to a VT-route channel.'
      ),
    },
    {
      code: '401',
      side: '4xx',
      title: t('Auth Failed / Direct Key Depleted'),
      cause: t(
        'Special note: if you use a direct-purchase API Key, running out of balance will return 401! Otherwise caused by a mistyped key, disabled token, missing Authorization header, or pasting a redemption code.'
      ),
      fix: t(
        'Direct-purchase key users: check remaining balance at Standalone Balance Checker first. Registered users: re-copy your full sk- key from Token Management with no extra spaces.'
      ),
    },
    {
      code: '402',
      side: '4xx',
      title: t('Insufficient Balance or Quota'),
      cause: t(
        'Standard billing insufficient-funds code (note: on this site, empty balance more commonly shows 403 for accounts or 401 for direct-purchase keys).'
      ),
      fix: t(
        'Top up in Wallet (or check Standalone Balance Checker for direct-purchase keys) and ensure Unlimited Quota is checked on your token.'
      ),
    },
    {
      code: '403',
      side: '4xx',
      title: t('Insufficient Balance / Quota or Upstream Depleted'),
      cause: t(
        'Usually means out of balance—two distinct cases: (1) If the error message displays 🔮, your own account or token quota is empty; (2) If there is no 🔮, an upstream channel key ran out of funds (or model/group access was denied).'
      ),
      fix: t(
        'Saw 🔮: top up in Wallet and confirm Unlimited Quota is checked on your token. No 🔮: not your balance—simply switch to another channel prefix and wait for the webmaster to refill upstream.'
      ),
    },
    {
      code: '404',
      side: '4xx',
      title: t('Endpoint or Model Not Found'),
      cause: t(
        'Base URL is missing the trailing /v1, endpoint path is wrong, or a manually typed model ID missed a bracket or character.'
      ),
      fix: t(
        'Use https://api.yuyanjia.top/v1 (or Beijing https://82.156.90.32:3010/v1) and fetch models directly in your client instead of typing by hand.'
      ),
    },
    {
      code: '408',
      side: '4xx',
      title: t('Request Timeout'),
      cause: t(
        'Local network jitter, long reasoning time on thinking models, or an overly short client timeout limit.'
      ),
      fix: t(
        'Enable streaming output, raise client timeout settings, trim excessive chat history, or switch between Hong Kong and Beijing servers.'
      ),
    },
    {
      code: '413',
      side: '4xx',
      title: t('Payload Too Large'),
      cause: t(
        'Chat history + worldbook context is too huge, or attached images/files exceed upstream size limits.'
      ),
      fix: t(
        'Compress uploaded images, prune old chat turns, or summarize the plot and start a new session.'
      ),
    },
    {
      code: '422',
      side: '4xx',
      title: t('Unprocessable Parameters'),
      cause: t(
        'JSON syntax is valid, but a feature in the payload (such as specific tool calls or custom reasoning fields) is unsupported by the channel.'
      ),
      fix: t(
        'Turn off unsupported tool-calling / experimental parameters in your client, or switch to an official forward channel.'
      ),
    },
    {
      code: '429',
      side: '4xx',
      title: t('Too Many Requests / Rate Limited'),
      cause: t(
        'RPM/TPM or concurrency exceeded, or the upstream account pool (especially discount/reverse pools) is congested during peak hours.'
      ),
      fix: t(
        'Wait 10–30 seconds before retrying rather than spamming refresh, or switch to another channel prefix for the same model family.'
      ),
    },
    {
      code: '500',
      side: '5xx',
      title: t('Internal Server Error'),
      cause: t(
        'Unexpected internal exception inside the relay gateway or upstream provider (common when reverse channels hiccup).'
      ),
      fix: t(
        'Retry once or switch to a backup channel prefix; if multiple forward channels fail persistently, report with a screenshot in the API user group.'
      ),
    },
    {
      code: '501',
      side: '5xx',
      title: t('Endpoint Not Implemented'),
      cause: t(
        'The client called a non-standard endpoint unsupported by the channel (for example /v1/responses/compact).'
      ),
      fix: t(
        'Switch client protocol back to standard OpenAI Chat Completions (/v1/chat/completions) or disable the corresponding experimental toggle.'
      ),
    },
    {
      code: '502',
      side: '5xx',
      title: t('Bad Gateway'),
      cause: t(
        'Gateway failed to reach upstream, upstream node went down momentarily, or cross-border network route fluctuated.'
      ),
      fix: t(
        'Switch to another channel prefix or toggle between the Hong Kong main URL and Beijing backup URL, then retry.'
      ),
    },
    {
      code: '503',
      side: '5xx',
      title: t('Service Temporarily Unavailable'),
      cause: t(
        'Upstream servers are overloaded, under maintenance, or all accounts in a small channel pool are temporarily busy.'
      ),
      fix: t(
        'Wait briefly and retry, or pivot to an alternative channel tier with larger capacity (such as [按量MAXCC], [enterprise], or unprefixed direct routes).'
      ),
    },
    {
      code: '504',
      side: '5xx',
      title: t('Gateway Timeout'),
      cause: t(
        'Upstream took too long to return the first byte on heavy context/thinking tasks, or non-streaming generation stalled.'
      ),
      fix: t(
        'Turn on Streaming (Stream), shorten ultra-long prompts, or switch to a faster Flash / Sonnet model or alternate entry line.'
      ),
    },
  ]
}
