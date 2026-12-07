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
import { Calculator, Droplets, Scale, Tag } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { AnimateInView } from '@/components/animate-in-view'

export function Manifesto() {
  const { t, i18n } = useTranslation()
  const wordGap =
    i18n.language.startsWith('zh') || i18n.language.startsWith('ja') ? '' : ' '

  return (
    <section className='relative z-10 px-5 py-14 sm:px-6 md:py-20'>
      <div className='mx-auto max-w-6xl'>
        <AnimateInView className='mb-10 max-w-2xl'>
          <div className='mb-3 inline-flex items-center gap-2 rounded-full border border-amber-500/25 bg-amber-500/10 px-3 py-1 text-xs font-semibold text-amber-700 dark:border-amber-400/25 dark:text-amber-300'>
            <Scale aria-hidden='true' className='size-3.5' />
            <span>{t('Prophet Covenant')}</span>
          </div>
          <h2 className='text-2xl font-extrabold tracking-tight text-slate-900 sm:text-3xl dark:text-slate-50'>
            {t('Prophet Bottom Line: Rejecting “Dark Magic” in the API World')}
          </h2>
          <p className='mt-3 text-sm leading-relaxed text-slate-600 sm:text-base dark:text-slate-400'>
            {t(
              'Running a site is like being a person: clear, honest, and upfront. We pledge to uphold three bottom lines:'
            )}
          </p>
        </AnimateInView>

        <div className='grid grid-cols-1 gap-5 md:grid-cols-3'>
          {/* 01 Pure & Unwatered */}
          <AnimateInView
            animation='scale-in'
            delay={0}
            className='prophet-bento-card relative overflow-hidden rounded-2xl p-6 sm:p-7'
          >
            <div
              aria-hidden='true'
              className='absolute inset-x-0 top-0 h-px bg-gradient-to-r from-transparent via-cyan-400/70 to-transparent'
            />
            <div className='mb-5 flex items-center justify-between'>
              <div
                aria-hidden='true'
                className='flex size-11 items-center justify-center rounded-xl border border-cyan-500/25 bg-cyan-500/10 text-cyan-600 dark:text-cyan-400'
              >
                <Droplets className='size-5' strokeWidth={1.8} />
              </div>
              <span className='rounded border border-indigo-500/15 px-2 py-0.5 font-mono text-xs font-bold text-slate-500 tabular-nums dark:border-violet-300/15 dark:text-slate-400'>
                01
              </span>
            </div>
            <h3 className='mb-2.5 text-base font-bold text-slate-900 sm:text-lg dark:text-slate-50'>
              {t('Pure & Unwatered')}
            </h3>
            <p className='text-sm leading-relaxed text-slate-600 dark:text-slate-300'>
              {t(
                'We never race to the bottom with low-quality “watered-down” sites or pad channels with degraded models—only'
              )}
              {wordGap}
              <b className='font-semibold text-slate-900 dark:text-slate-50'>
                {t('pure')}
              </b>
              {wordGap}
              {t(
                'magic sources to safeguard your chat experience. (Of course, if the official upstream itself acts up, even a prophet cannot reverse fate.)'
              )}
            </p>
          </AnimateInView>

          {/* 02 No Math Games */}
          <AnimateInView
            animation='scale-in'
            delay={100}
            className='prophet-bento-card relative overflow-hidden rounded-2xl p-6 sm:p-7'
          >
            <div
              aria-hidden='true'
              className='absolute inset-x-0 top-0 h-px bg-gradient-to-r from-transparent via-violet-400/70 to-transparent'
            />
            <div className='mb-5 flex items-center justify-between'>
              <div
                aria-hidden='true'
                className='flex size-11 items-center justify-center rounded-xl border border-violet-500/25 bg-violet-500/10 text-violet-600 dark:text-violet-400'
              >
                <Calculator className='size-5' strokeWidth={1.8} />
              </div>
              <span className='rounded border border-amber-500/30 bg-amber-500/10 px-2.5 py-0.5 font-mono text-xs font-bold text-amber-700 dark:text-amber-300'>
                {t('1:1 Top-up')}
              </span>
            </div>
            <h3 className='mb-2.5 text-base font-bold text-slate-900 sm:text-lg dark:text-slate-50'>
              {t('No Math Games')}
            </h3>
            <p className='text-sm leading-relaxed text-slate-600 dark:text-slate-300'>
              {t(
                'Tired of brain-twisting “pay 100 get 2000 calls with complex model multipliers”? No confusing exchange rates here—'
              )}
              <b className='font-semibold text-amber-600 dark:text-amber-400'>
                {t('1 CNY equals 1 CNY')}
              </b>
              {t(
                '. Clear pricing and transparent consumption that never leaves you dizzy.'
              )}
            </p>
          </AnimateInView>

          {/* 03 No Smoke and Mirrors */}
          <AnimateInView
            animation='scale-in'
            delay={200}
            className='prophet-bento-card relative overflow-hidden rounded-2xl p-6 sm:p-7'
          >
            <div
              aria-hidden='true'
              className='absolute inset-x-0 top-0 h-px bg-gradient-to-r from-transparent via-amber-400/70 to-transparent'
            />
            <div className='mb-5 flex items-center justify-between'>
              <div
                aria-hidden='true'
                className='flex size-11 items-center justify-center rounded-xl border border-amber-500/25 bg-amber-500/10 text-amber-600 dark:text-amber-400'
              >
                <Tag className='size-5' strokeWidth={1.8} />
              </div>
              <span className='rounded border border-indigo-500/15 px-2 py-0.5 font-mono text-xs font-bold text-slate-500 tabular-nums dark:border-violet-300/15 dark:text-slate-400'>
                03
              </span>
            </div>
            <h3 className='mb-2.5 text-base font-bold text-slate-900 sm:text-lg dark:text-slate-50'>
              {t('No Smoke and Mirrors')}
            </h3>
            <p className='text-sm leading-relaxed text-slate-600 dark:text-slate-300'>
              {t(
                'We never use gimmicky names like “Special Edition” or “Mystery Dedicated Line” to fool users. Model origins are crystal clear—'
              )}
              <b className='font-semibold text-slate-900 dark:text-slate-50'>
                {t('whatever channel it is, we label it honestly')}
              </b>
              {t(', with zero bait-and-switch.')}
            </p>
          </AnimateInView>
        </div>
      </div>
    </section>
  )
}
