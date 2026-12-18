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
import { ShieldAlert, Terminal } from 'lucide-react'
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { AnimateInView } from '@/components/animate-in-view'
import { cn } from '@/lib/utils'

import { type ErrorSide, getErrorCodeItems } from '../data'

export function ErrorGuideSection() {
  const { t } = useTranslation()
  const [sideFilter, setSideFilter] = useState<'all' | ErrorSide>('all')
  const [selectedCode, setSelectedCode] = useState<string | null>(null)

  const allErrors = useMemo(() => getErrorCodeItems(t), [t])

  const visibleErrors = useMemo(() => {
    return allErrors.filter((item) => {
      if (selectedCode) return item.code === selectedCode
      if (sideFilter === 'all') return true
      return item.side === sideFilter
    })
  }, [allErrors, selectedCode, sideFilter])

  return (
    <section
      id='errors'
      className='relative z-10 scroll-mt-20 px-5 py-12 sm:px-6 md:py-16'
    >
      <div className='mx-auto max-w-6xl'>
        {/* Header + 4xx/5xx Triage Board */}
        <div className='mb-8 grid grid-cols-1 gap-6 lg:grid-cols-12 lg:items-stretch'>
          <AnimateInView className='flex flex-col justify-center lg:col-span-7'>
            <div className='mb-3 inline-flex w-fit items-center gap-2 rounded-full border border-rose-500/25 bg-rose-500/10 px-3 py-1 text-xs font-semibold text-rose-700 dark:border-rose-400/25 dark:text-rose-300'>
              <ShieldAlert aria-hidden='true' className='size-3.5' />
              <span>{t('OpenAI & Claude Compatible · Debug Board')}</span>
            </div>

            <h2 className='text-2xl font-extrabold tracking-tight text-slate-900 sm:text-3xl dark:text-slate-50'>
              {t('Common API Error Code Quick Reference')}
            </h2>

            <p className='mt-2.5 text-sm leading-relaxed text-slate-600 sm:text-base dark:text-slate-400'>
              {t(
                'Most connection failures hide in three places: whether Base URL ends with /v1, whether your sk- key is complete without spaces, and whether the model ID includes its full [channel prefix].'
              )}
            </p>
          </AnimateInView>

          {/* Right Triage Terminal Card */}
          <AnimateInView
            animation='scale-in'
            delay={80}
            className='prophet-bento-card relative overflow-hidden rounded-2xl p-5 sm:p-6 lg:col-span-5'
          >
            <div
              aria-hidden='true'
              className='absolute inset-x-0 top-0 h-px bg-gradient-to-r from-transparent via-amber-400/75 to-transparent'
            />
            <div className='mb-3.5 flex items-center justify-between'>
              <div className='flex items-center gap-1.5'>
                <span className='size-2.5 rounded-full bg-rose-400/85' />
                <span className='size-2.5 rounded-full bg-amber-400/85' />
                <span className='size-2.5 rounded-full bg-emerald-400/85' />
              </div>
              <span className='inline-flex items-center gap-1 font-mono text-[11px] text-slate-500 dark:text-slate-400'>
                <Terminal aria-hidden='true' className='size-3' />
                <span>cause → fix</span>
              </span>
            </div>

            <h3 className='text-sm font-bold text-slate-900 sm:text-base dark:text-slate-50'>
              {t('First Triage: Request Side or Upstream Side?')}
            </h3>

            <div className='mt-3.5 grid grid-cols-2 gap-3'>
              <button
                type='button'
                onClick={() => {
                  setSelectedCode(null)
                  setSideFilter((prev) => (prev === '4xx' ? 'all' : '4xx'))
                }}
                className={cn(
                  'prophet-inner-panel rounded-xl p-3 text-left transition-all',
                  sideFilter === '4xx' &&
                    !selectedCode &&
                    'border-cyan-500/50 ring-1 ring-cyan-500/30 dark:border-cyan-400/50'
                )}
              >
                <div className='font-mono text-sm font-extrabold text-cyan-700 dark:text-cyan-300'>
                  4xx · {t('Request Side')}
                </div>
                <p className='mt-1 text-xs leading-relaxed text-slate-600 dark:text-slate-300'>
                  {t(
                    'Parameters, API Key, quota, model ID, Base URL, or context size.'
                  )}
                </p>
              </button>

              <button
                type='button'
                onClick={() => {
                  setSelectedCode(null)
                  setSideFilter((prev) => (prev === '5xx' ? 'all' : '5xx'))
                }}
                className={cn(
                  'prophet-inner-panel rounded-xl p-3 text-left transition-all',
                  sideFilter === '5xx' &&
                    !selectedCode &&
                    'border-amber-500/50 ring-1 ring-amber-500/30 dark:border-amber-400/50'
                )}
              >
                <div className='font-mono text-sm font-extrabold text-amber-700 dark:text-amber-300'>
                  5xx · {t('Upstream Side')}
                </div>
                <p className='mt-1 text-xs leading-relaxed text-slate-600 dark:text-slate-300'>
                  {t(
                    'Relay gateway, upstream overload, pool congestion, or network route.'
                  )}
                </p>
              </button>
            </div>
          </AnimateInView>
        </div>

        {/* Scan Codes Bar */}
        <div className='prophet-glass-panel mb-7 flex flex-wrap items-center gap-2 rounded-2xl p-3.5 sm:px-4'>
          <span className='mr-1 font-mono text-xs font-semibold text-slate-500 dark:text-slate-400'>
            {t('Scan codes:')}
          </span>

          <button
            type='button'
            onClick={() => {
              setSelectedCode(null)
              setSideFilter('all')
            }}
            className={cn(
              'rounded-lg px-2.5 py-1 text-xs font-semibold transition-all',
              sideFilter === 'all' && !selectedCode
                ? 'bg-gradient-to-r from-indigo-600 to-violet-600 text-white shadow-sm'
                : 'text-slate-600 hover:bg-indigo-500/10 dark:text-slate-300 dark:hover:bg-violet-400/10'
            )}
          >
            {t('All')}
          </button>

          {allErrors.map((err) => {
            const isSelected = selectedCode === err.code
            const is4xx = err.side === '4xx'
            let codeButtonClass =
              'border-amber-500/25 bg-amber-500/[0.08] text-amber-800 hover:border-amber-500/50 dark:border-amber-400/25 dark:bg-amber-400/[0.08] dark:text-amber-200'
            if (isSelected) {
              codeButtonClass =
                'border-amber-500 bg-amber-500 text-slate-950 shadow-[0_0_16px_-3px_rgba(245,158,11,0.65)]'
            } else if (is4xx) {
              codeButtonClass =
                'border-cyan-500/20 bg-cyan-500/[0.07] text-cyan-800 hover:border-cyan-500/45 dark:border-cyan-400/20 dark:bg-cyan-400/[0.08] dark:text-cyan-200'
            }

            return (
              <button
                key={err.code}
                type='button'
                onClick={() =>
                  setSelectedCode((prev) =>
                    prev === err.code ? null : err.code
                  )
                }
                className={cn(
                  'rounded-lg border px-2.5 py-1 font-mono text-xs font-bold tabular-nums transition-all',
                  codeButtonClass
                )}
              >
                {err.code}
              </button>
            )
          })}
        </div>

        {/* Gemini Safety Filter ("Armor") & 400 Sensitive-Word Callout */}
        {sideFilter !== '5xx' &&
          (selectedCode === null || selectedCode === '400') && (
            <AnimateInView className='prophet-bento-card relative mb-6 overflow-hidden rounded-2xl border border-amber-500/25 p-5 sm:p-6 dark:border-amber-400/25'>
              <div
                aria-hidden='true'
                className='absolute inset-x-0 top-0 h-px bg-gradient-to-r from-transparent via-rose-400/80 to-transparent'
              />
              <div className='flex flex-wrap items-center gap-2'>
                <span className='inline-flex items-center gap-1.5 rounded-lg border border-rose-500/30 bg-rose-500/12 px-2.5 py-0.5 text-xs font-bold text-rose-700 dark:border-rose-400/35 dark:bg-rose-400/15 dark:text-rose-200'>
                  <ShieldAlert aria-hidden='true' className='size-3.5' />
                  <span>{t('Gemini 400 Safety Block')}</span>
                </span>
                <h3 className='text-sm font-extrabold text-slate-900 sm:text-base dark:text-slate-50'>
                  {t(
                    'Gemini Safety Filter (“Armor”) & 400 Sensitive-Word False Positives'
                  )}
                </h3>
              </div>

              <div className='mt-3.5 grid grid-cols-1 gap-3 md:grid-cols-3'>
                <div className='prophet-inner-panel rounded-xl p-3.5 text-xs leading-relaxed text-slate-600 sm:text-[13px] dark:text-slate-300'>
                  <div className='mb-1 font-bold text-slate-900 dark:text-slate-100'>
                    {t('01 · Multiple 4-Series Tightenings—Now Stricter Than Claude')}
                  </div>
                  {t(
                    'Veteran players remember Gemini as having the lightest safety filter among the Big Three, but since the 4-series launched and went through multiple rounds of official tightening, its overall censorship is now stricter than Claude’s.'
                  )}
                </div>

                <div className='prophet-inner-panel rounded-xl p-3.5 text-xs leading-relaxed text-slate-600 sm:text-[13px] dark:text-slate-300'>
                  <div className='mb-1 font-bold text-slate-900 dark:text-slate-100'>
                    {t('02 · Two Mainstream Routes (VT vs. AIS)—AIS Triggers Far Easier')}
                  </div>
                  {t(
                    'Despite all the different channel prefixes on the market, mainstream routes mostly stem from Google’s commercial cloud Vertex (VT) or developer platform AI Studio (AIS). Because AIS serves free and individual developers worldwide, it enforces a harsh pre-screening word filter that frequently flags unrelated everyday words, whereas VT is noticeably more moderate.'
                  )}
                </div>

                <div className='prophet-inner-panel rounded-xl p-3.5 text-xs leading-relaxed text-slate-600 sm:text-[13px] dark:text-slate-300'>
                  <div className='mb-1 font-bold text-slate-900 dark:text-slate-100'>
                    {t('03 · Not Necessarily NSFW—Blind Re-Rolling Won’t Help')}
                  </div>
                  {t(
                    'Hitting this error often has nothing to do with NSFW content—an ordinary word in context simply tripped the keyword list. Because the request is bounced back before ever reaching the model, re-rolling unchanged will only repeat the exact same error; edit or trim your latest input in chunks to spot the culprit word, or pivot to a VT-route channel.'
                  )}
                </div>
              </div>

              <div className='mt-3 rounded-xl border border-amber-500/20 bg-amber-500/[0.06] px-3.5 py-2.5 font-mono text-[11.5px] leading-relaxed text-slate-700 sm:text-xs dark:border-amber-400/20 dark:bg-amber-400/[0.06] dark:text-slate-200'>
                <span className='mr-1.5 font-sans font-bold text-amber-700 dark:text-amber-300'>
                  {t('Typical 400 Error:')}
                </span>
                {t(
                  '400 — Your submitted Prompt was flagged by the Google AI Studio content safety system as “containing sensitive words”, triggering its Generative AI Prohibited Use Policy.'
                )}
              </div>
            </AnimateInView>
          )}

        {/* Troubleshooting Cards Grid */}
        <div className='grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-3'>
          {visibleErrors.map((err) => {
            const is4xx = err.side === '4xx'
            return (
              <article
                key={err.code}
                className='prophet-bento-card relative flex flex-col overflow-hidden rounded-2xl p-5'
              >
                <div
                  aria-hidden='true'
                  className={cn(
                    'absolute inset-x-0 top-0 h-px bg-gradient-to-r from-transparent to-transparent',
                    is4xx ? 'via-cyan-400/70' : 'via-amber-400/75'
                  )}
                />

                {/* Code + Title */}
                <div className='mb-3.5 flex items-center justify-between gap-2'>
                  <div className='flex items-center gap-2.5'>
                    <span
                      className={cn(
                        'inline-flex items-center justify-center rounded-lg border px-2.5 py-0.5 font-mono text-sm font-extrabold tabular-nums',
                        is4xx
                          ? 'border-cyan-500/30 bg-cyan-500/12 text-cyan-800 dark:border-cyan-400/35 dark:bg-cyan-400/15 dark:text-cyan-200'
                          : 'border-amber-500/35 bg-amber-500/12 text-amber-800 dark:border-amber-400/35 dark:bg-amber-400/15 dark:text-amber-200'
                      )}
                    >
                      {err.code}
                    </span>
                    <h3 className='text-base font-bold text-slate-900 dark:text-slate-50'>
                      {err.title}
                    </h3>
                  </div>

                  <span className='rounded border border-indigo-500/15 px-1.5 py-0.5 font-mono text-[10px] font-semibold text-slate-500 dark:border-violet-300/15 dark:text-slate-400'>
                    {is4xx ? t('Request') : t('Upstream')}
                  </span>
                </div>

                {/* Cause & Fix */}
                <div className='flex flex-1 flex-col gap-2.5 text-xs leading-relaxed sm:text-[13px]'>
                  <div className='prophet-inner-panel rounded-xl px-3 py-2.5'>
                    <span className='mr-1.5 inline-block rounded bg-rose-500/12 px-1.5 py-0.2 text-[11px] font-bold text-rose-700 dark:bg-rose-400/15 dark:text-rose-300'>
                      {t('Cause')}
                    </span>
                    <span className='text-slate-600 dark:text-slate-300'>
                      {err.cause}
                    </span>
                  </div>

                  <div className='mt-auto rounded-xl border border-emerald-500/20 bg-emerald-500/[0.06] px-3 py-2.5 dark:border-emerald-400/20 dark:bg-emerald-400/[0.06]'>
                    <span className='mr-1.5 inline-block rounded bg-emerald-500/15 px-1.5 py-0.2 text-[11px] font-bold text-emerald-800 dark:bg-emerald-400/20 dark:text-emerald-300'>
                      {t('Fix')}
                    </span>
                    <span className='text-slate-700 dark:text-slate-200'>
                      {err.fix}
                    </span>
                  </div>
                </div>
              </article>
            )
          })}
        </div>
      </div>
    </section>
  )
}
