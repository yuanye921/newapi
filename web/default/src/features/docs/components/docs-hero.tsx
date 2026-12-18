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
import { Link } from '@tanstack/react-router'
import {
  ArrowUpRight,
  BookOpen,
  Coins,
  Gauge,
  Layers,
  Sparkles,
  Ticket,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { AnimateInView } from '@/components/animate-in-view'

export function DocsHero() {
  const { t } = useTranslation()

  return (
    <section className='relative z-10 px-5 pt-28 pb-12 sm:px-6 md:pt-32 md:pb-16'>
      <div className='mx-auto max-w-6xl'>
        <AnimateInView className='mx-auto max-w-3xl text-center'>
          <div className='mb-4 inline-flex items-center gap-2 rounded-full border border-amber-500/30 bg-amber-500/10 px-3.5 py-1 text-xs font-semibold text-amber-700 shadow-[0_0_24px_-6px_rgba(245,158,11,0.45)] dark:border-amber-400/30 dark:text-amber-300'>
            <Sparkles aria-hidden='true' className='size-3.5' />
            <span>{t('Prophet Grimoire · Channel & Debug Guide')}</span>
          </div>

          <h1 className='text-3xl font-extrabold tracking-tight text-slate-900 sm:text-4xl md:text-5xl dark:text-slate-50'>
            {t('Model Channel Guide &')}{' '}
            <span className='bg-gradient-to-r from-indigo-600 via-violet-600 to-amber-500 bg-clip-text text-transparent dark:from-indigo-300 dark:via-violet-300 dark:to-amber-300'>
              {t('Error Reference')}
            </span>
          </h1>

          <p className='mx-auto mt-4 max-w-2xl text-sm leading-relaxed text-slate-600 sm:text-base dark:text-slate-300'>
            {t(
              'Every model on the site has been personally tested and screened. There is no single perfect model—only the one that best fits your current scene. When a route hiccups or throws an error, check below and switch to a backup channel.'
            )}
          </p>

          {/* Action & Anchor Bar */}
          <div className='mt-7 flex flex-wrap items-center justify-center gap-2.5'>
            <Link
              to='/pricing'
              className='inline-flex h-10 items-center gap-1.5 rounded-xl bg-gradient-to-r from-indigo-600 via-violet-600 to-purple-600 px-4 text-xs font-semibold text-white shadow-[0_8px_24px_-6px_rgba(124,58,237,0.55)] transition-all hover:brightness-110 sm:text-sm'
            >
              <span>{t('Open Model Square')}</span>
              <ArrowUpRight aria-hidden='true' className='size-4' />
            </Link>

            <a
              href='https://guides.yuyanjia.top/'
              target='_blank'
              rel='noopener noreferrer'
              className='prophet-inner-panel inline-flex h-10 items-center gap-1.5 rounded-xl px-4 text-xs font-semibold text-slate-700 transition-colors hover:border-amber-500/40 hover:text-amber-700 sm:text-sm dark:text-slate-200 dark:hover:border-amber-400/40 dark:hover:text-amber-300'
            >
              <BookOpen aria-hidden='true' className='size-3.5' />
              <span>{t('Beginner Tutorial Hub')}</span>
              <ArrowUpRight aria-hidden='true' className='size-3.5 opacity-75' />
            </a>
          </div>

          {/* Section Quick Jump Pills */}
          <nav
            aria-label={t('Page sections')}
            className='mt-5 flex flex-wrap items-center justify-center gap-2 text-xs'
          >
            <a
              href='#billing'
              className='rounded-full border border-indigo-500/20 bg-indigo-500/8 px-3 py-1 font-medium text-slate-700 transition-colors hover:border-indigo-500/45 hover:text-indigo-700 dark:border-violet-300/15 dark:bg-violet-400/8 dark:text-slate-300 dark:hover:border-violet-300/40 dark:hover:text-white'
            >
              {t('1. Billing Modes')}
            </a>
            <a
              href='#primer'
              className='rounded-full border border-indigo-500/20 bg-indigo-500/8 px-3 py-1 font-medium text-slate-700 transition-colors hover:border-indigo-500/45 hover:text-indigo-700 dark:border-violet-300/15 dark:bg-violet-400/8 dark:text-slate-300 dark:hover:border-violet-300/40 dark:hover:text-white'
            >
              {t('2. Pricing & Pool Primer')}
            </a>
            <a
              href='#channels'
              className='rounded-full border border-indigo-500/20 bg-indigo-500/8 px-3 py-1 font-medium text-slate-700 transition-colors hover:border-indigo-500/45 hover:text-indigo-700 dark:border-violet-300/15 dark:bg-violet-400/8 dark:text-slate-300 dark:hover:border-violet-300/40 dark:hover:text-white'
            >
              {t('3. Channel Directory')}
            </a>
            <a
              href='#errors'
              className='rounded-full border border-indigo-500/20 bg-indigo-500/8 px-3 py-1 font-medium text-slate-700 transition-colors hover:border-indigo-500/45 hover:text-indigo-700 dark:border-violet-300/15 dark:bg-violet-400/8 dark:text-slate-300 dark:hover:border-violet-300/40 dark:hover:text-white'
            >
              {t('4. Error Code Board')}
            </a>
            <a
              href='#notes'
              className='rounded-full border border-indigo-500/20 bg-indigo-500/8 px-3 py-1 font-medium text-slate-700 transition-colors hover:border-indigo-500/45 hover:text-indigo-700 dark:border-violet-300/15 dark:bg-violet-400/8 dark:text-slate-300 dark:hover:border-violet-300/40 dark:hover:text-white'
            >
              {t('5. Webmaster Notes')}
            </a>
          </nav>
        </AnimateInView>

        {/* Prefix Copy Reminder Strip */}
        <AnimateInView
          delay={60}
          className='prophet-inner-panel mx-auto mt-8 flex max-w-4xl flex-col items-start gap-2.5 rounded-2xl border border-amber-500/25 bg-amber-500/[0.06] px-4 py-3.5 text-xs sm:flex-row sm:items-center sm:px-5 sm:text-[13px]'
        >
          <span className='shrink-0 rounded-md border border-amber-500/35 bg-amber-500/15 px-2 py-0.5 font-mono text-[11px] font-bold text-amber-800 dark:text-amber-300'>
            {t('Naming Rule')}
          </span>
          <p className='leading-relaxed text-slate-700 dark:text-slate-200'>
            {t(
              'Channel prefixes like [按量MAXCC] or [enterprise] are part of the official model ID. Always copy the square brackets intact, or simply click “Fetch Models” inside your client to avoid 404 typos.'
            )}
          </p>
        </AnimateInView>

        {/* Billing Modes Comparison (#billing) */}
        <div id='billing' className='mt-12 scroll-mt-24'>
          <AnimateInView className='mb-6 flex flex-col gap-1.5 sm:flex-row sm:items-end sm:justify-between'>
            <div>
              <h2 className='text-xl font-extrabold tracking-tight text-slate-900 sm:text-2xl dark:text-slate-50'>
                {t('Token-Based vs. Per-Request: How to Choose?')}
              </h2>
              <p className='mt-1 text-xs text-slate-600 sm:text-sm dark:text-slate-400'>
                {t(
                  'Pick according to your chatting habit—check real-time rates in Model Square at any time.'
                )}
              </p>
            </div>
          </AnimateInView>

          <div className='grid grid-cols-1 gap-5 md:grid-cols-3'>
            {/* Token-based */}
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
                  <Gauge aria-hidden='true' className='size-5' />
                </div>
                <span className='rounded-full border border-cyan-500/25 bg-cyan-500/10 px-2.5 py-0.5 text-[11px] font-semibold text-cyan-700 dark:text-cyan-300'>
                  {t('Like a Water Meter')}
                </span>
              </div>
              <h3 className='text-base font-bold text-slate-900 sm:text-lg dark:text-slate-50'>
                {t('Token-Based Billing')}
              </h3>
              <p className='mt-2.5 flex-1 text-xs leading-relaxed text-slate-600 sm:text-sm dark:text-slate-300'>
                {t(
                  'Pay strictly for what you use (input + output tokens). Remember that “input” includes character cards, presets, worldbooks, and attached chat history—the longer the history, the higher each turn costs. Cache hits enjoy steep discounts.'
                )}
              </p>
              <div className='mt-4 rounded-xl border border-cyan-500/15 bg-cyan-500/[0.05] px-3.5 py-2.5 text-xs text-slate-700 dark:text-slate-300'>
                <b className='font-semibold text-cyan-700 dark:text-cyan-300'>
                  {t('Best for:')}
                </b>{' '}
                {t(
                  'Short-to-medium chats and users who prefer paying strictly by actual token usage.'
                )}
              </div>
            </AnimateInView>

            {/* Per-request */}
            <AnimateInView
              animation='scale-in'
              delay={80}
              className='prophet-bento-card relative flex flex-col overflow-hidden rounded-2xl p-6'
            >
              <div
                aria-hidden='true'
                className='absolute inset-x-0 top-0 h-px bg-gradient-to-r from-transparent via-amber-400/70 to-transparent'
              />
              <div className='mb-4 flex items-center justify-between'>
                <div className='flex size-10 items-center justify-center rounded-xl border border-amber-500/25 bg-amber-500/10 text-amber-600 dark:text-amber-400'>
                  <Ticket aria-hidden='true' className='size-5' />
                </div>
                <span className='rounded-full border border-amber-500/25 bg-amber-500/10 px-2.5 py-0.5 text-[11px] font-semibold text-amber-700 dark:text-amber-300'>
                  {t('Like a Bus Ticket')}
                </span>
              </div>
              <h3 className='text-base font-bold text-slate-900 sm:text-lg dark:text-slate-50'>
                {t('Per-Request Billing')}
              </h3>
              <p className='mt-2.5 flex-1 text-xs leading-relaxed text-slate-600 sm:text-sm dark:text-slate-300'>
                {t(
                  'One request charges one flat fee regardless of how long the reply or worldbook is. Keep in mind each retry or swipe counts as a new ticket, and queue speed or stability varies across per-call pools.'
                )}
              </p>
              <div className='mt-4 rounded-xl border border-amber-500/15 bg-amber-500/[0.05] px-3.5 py-2.5 text-xs text-slate-700 dark:text-slate-300'>
                <b className='font-semibold text-amber-700 dark:text-amber-300'>
                  {t('Best for:')}
                </b>{' '}
                {t(
                  'Heavy worldbooks, deep long-form story arcs, and players who dislike watching word counts.'
                )}
              </div>
            </AnimateInView>

            {/* Dynamic tiered */}
            <AnimateInView
              animation='scale-in'
              delay={160}
              className='prophet-bento-card relative flex flex-col overflow-hidden rounded-2xl p-6'
            >
              <div
                aria-hidden='true'
                className='absolute inset-x-0 top-0 h-px bg-gradient-to-r from-transparent via-violet-400/70 to-transparent'
              />
              <div className='mb-4 flex items-center justify-between'>
                <div className='flex size-10 items-center justify-center rounded-xl border border-violet-500/25 bg-violet-500/10 text-violet-600 dark:text-violet-400'>
                  <Layers aria-hidden='true' className='size-5' />
                </div>
                <span className='rounded-full border border-violet-500/25 bg-violet-500/10 px-2.5 py-0.5 text-[11px] font-semibold text-violet-700 dark:text-violet-300'>
                  {t('Context Tiers')}
                </span>
              </div>
              <h3 className='text-base font-bold text-slate-900 sm:text-lg dark:text-slate-50'>
                {t('Dynamic Tiered Billing')}
              </h3>
              <p className='mt-2.5 flex-1 text-xs leading-relaxed text-slate-600 sm:text-sm dark:text-slate-300'>
                {t(
                  'Used on most GPT and DeepSeek V4 models: still metered by tokens, with automatic context brackets (for example standard rate up to 272K context, and a higher long_context tier beyond that).'
                )}
              </p>
              <div className='mt-4 flex items-center gap-2 rounded-xl border border-violet-500/15 bg-violet-500/[0.05] px-3.5 py-2.5 text-xs text-slate-700 dark:text-slate-300'>
                <Coins
                  aria-hidden='true'
                  className='size-3.5 shrink-0 text-violet-600 dark:text-violet-300'
                />
                <span>
                  {t(
                    'Summarizing ultra-long logs periodically keeps every request inside the low standard tier.'
                  )}
                </span>
              </div>
            </AnimateInView>
          </div>
        </div>
      </div>
    </section>
  )
}
