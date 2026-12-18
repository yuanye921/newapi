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
import { Cpu, Scale, ShieldCheck, Tags } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { AnimateInView } from '@/components/animate-in-view'

export function ChannelPrimerSection() {
  const { t } = useTranslation()

  return (
    <section
      id='primer'
      className='relative z-10 scroll-mt-20 px-5 pt-4 pb-10 sm:px-6 md:pt-6 md:pb-12'
    >
      <div className='mx-auto max-w-6xl'>
        <AnimateInView className='mb-6 max-w-3xl'>
          <div className='mb-3 inline-flex items-center gap-2 rounded-full border border-amber-500/25 bg-amber-500/10 px-3 py-1 text-xs font-semibold text-amber-700 dark:border-amber-400/25 dark:text-amber-300'>
            <Scale aria-hidden='true' className='size-3.5' />
            <span>{t('Channel & Pool Primer')}</span>
          </div>
          <h2 className='text-xl font-extrabold tracking-tight text-slate-900 sm:text-2xl md:text-[26px] dark:text-slate-50'>
            {t(
              'API Pricing Has No Secret Tricks—You Get What You Pay For'
            )}
          </h2>
          <p className='mt-2 text-xs leading-relaxed text-slate-600 sm:text-sm dark:text-slate-400'>
            {t(
              'Wondering why seemingly identical models or channels can differ several-fold in price? Under the hood, it mostly comes down to three real cost variables:'
            )}
          </p>
        </AnimateInView>

        <div className='grid grid-cols-1 gap-5 md:grid-cols-3'>
          {/* 01 Pool Tiers & Account Purity */}
          <AnimateInView
            animation='scale-in'
            delay={0}
            className='prophet-bento-card relative flex flex-col overflow-hidden rounded-2xl p-6'
          >
            <div
              aria-hidden='true'
              className='absolute inset-x-0 top-0 h-px bg-gradient-to-r from-transparent via-cyan-400/70 to-transparent'
            />
            <div className='mb-4 flex items-center justify-between'>
              <div className='flex size-10 items-center justify-center rounded-xl border border-cyan-500/25 bg-cyan-500/10 text-cyan-600 dark:text-cyan-400'>
                <ShieldCheck aria-hidden='true' className='size-5' />
              </div>
              <span className='rounded border border-indigo-500/15 px-2 py-0.5 font-mono text-xs font-bold text-slate-500 tabular-nums dark:border-violet-300/15 dark:text-slate-400'>
                01
              </span>
            </div>
            <h3 className='text-base font-bold text-slate-900 sm:text-[17px] dark:text-slate-50'>
              {t('Same Channel Name, Different Pool Tiers & Purity')}
            </h3>
            <p className='mt-2.5 flex-1 text-xs leading-relaxed text-slate-600 sm:text-[13.5px] dark:text-slate-300'>
              {t(
                'Even under the same channel name, upstream account costs vary widely: free-trial vs. paid pools, personal vs. enterprise subscriptions (such as Kiro Personal vs. Enterprise), or different membership tiers (such as GPT Plus, Pro, and UltraFast) sit in completely different cost brackets. Account purity matters too—cheap black-market or high-risk pools can even be silently throttled and downgraded by the official provider to lower-tier models while keeping the same model name.'
              )}
            </p>
          </AnimateInView>

          {/* 02 Compute & Precision Specs */}
          <AnimateInView
            animation='scale-in'
            delay={80}
            className='prophet-bento-card relative flex flex-col overflow-hidden rounded-2xl p-6'
          >
            <div
              aria-hidden='true'
              className='absolute inset-x-0 top-0 h-px bg-gradient-to-r from-transparent via-violet-400/70 to-transparent'
            />
            <div className='mb-4 flex items-center justify-between'>
              <div className='flex size-10 items-center justify-center rounded-xl border border-violet-500/25 bg-violet-500/10 text-violet-600 dark:text-violet-400'>
                <Cpu aria-hidden='true' className='size-5' />
              </div>
              <span className='rounded border border-indigo-500/15 px-2 py-0.5 font-mono text-xs font-bold text-slate-500 tabular-nums dark:border-violet-300/15 dark:text-slate-400'>
                02
              </span>
            </div>
            <h3 className='text-base font-bold text-slate-900 sm:text-[17px] dark:text-slate-50'>
              {t('Same Model ID, Different Compute & Precision Specs')}
            </h3>
            <p className='mt-2.5 flex-1 text-xs leading-relaxed text-slate-600 sm:text-[13.5px] dark:text-slate-300'>
              {t(
                'Behind the exact same model ID, one provider may serve the full-precision original weights while another serves a compressed lower-precision build to cut GPU costs—especially common among domestic models that allow third-party self-hosting. Compressed builds are cheap and fine for casual short chats, but logic consistency and prose delicacy noticeably drop in complex worldbooks or long-form stories.'
              )}
            </p>
          </AnimateInView>

          {/* 03 Brand Prefix Analogy (Giorgio vs Emporio Armani) */}
          <AnimateInView
            animation='scale-in'
            delay={160}
            className='prophet-bento-card relative flex flex-col overflow-hidden rounded-2xl p-6'
          >
            <div
              aria-hidden='true'
              className='absolute inset-x-0 top-0 h-px bg-gradient-to-r from-transparent via-amber-400/75 to-transparent'
            />
            <div className='mb-4 flex items-center justify-between'>
              <div className='flex size-10 items-center justify-center rounded-xl border border-amber-500/25 bg-amber-500/10 text-amber-600 dark:text-amber-400'>
                <Tags aria-hidden='true' className='size-5' />
              </div>
              <span className='rounded border border-indigo-500/15 px-2 py-0.5 font-mono text-xs font-bold text-slate-500 tabular-nums dark:border-violet-300/15 dark:text-slate-400'>
                03
              </span>
            </div>
            <h3 className='text-base font-bold text-slate-900 sm:text-[17px] dark:text-slate-50'>
              {t('Similar Prefix, Different Product Line')}
            </h3>
            <p className='mt-2.5 flex-1 text-xs leading-relaxed text-slate-600 sm:text-[13.5px] dark:text-slate-300'>
              {t(
                'Just as Giorgio Armani and Emporio Armani are both genuinely Armani—you cannot call either one fake, yet their positioning and price are worlds apart—the API market often blurs related names too: for instance abbreviating cardless trial endpoints as official cloud direct lines, or grouping budget ecosystem tool routes under the banner of flagship channels. The names share a word, but the underlying cost and tier are not the same thing.'
              )}
            </p>
          </AnimateInView>
        </div>

        {/* Takeaway Strip */}
        <AnimateInView
          delay={200}
          className='prophet-inner-panel mt-5 rounded-2xl border border-indigo-500/20 bg-indigo-500/[0.04] px-4 py-3.5 text-xs leading-relaxed text-slate-700 sm:px-5 sm:text-[13px] dark:border-violet-300/15 dark:bg-violet-400/[0.05] dark:text-slate-200'
        >
          {t(
            'At the end of the day, there is no magic behind API pricing—you simply get what you pay for. We connect everything from flagship direct lines to budget-friendly pools so every budget has a choice, and we stick to labeling every source honestly so you always know what you are paying for.'
          )}
        </AnimateInView>
      </div>
    </section>
  )
}
