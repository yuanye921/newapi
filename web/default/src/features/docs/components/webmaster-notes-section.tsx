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
import { Feather, HeartHandshake, Network, Sparkles } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { AnimateInView } from '@/components/animate-in-view'

export function WebmasterNotesSection() {
  const { t } = useTranslation()

  return (
    <section
      id='notes'
      className='relative z-10 scroll-mt-20 px-5 pt-10 pb-20 sm:px-6 md:pt-14 md:pb-24'
    >
      <div className='mx-auto max-w-6xl'>
        <AnimateInView className='mb-8 max-w-2xl'>
          <div className='mb-3 inline-flex items-center gap-2 rounded-full border border-amber-500/25 bg-amber-500/10 px-3 py-1 text-xs font-semibold text-amber-700 dark:border-amber-400/25 dark:text-amber-300'>
            <Feather aria-hidden='true' className='size-3.5' />
            <span>{t('Must-Read Before Topping Up')}</span>
          </div>
          <h2 className='text-2xl font-extrabold tracking-tight text-slate-900 sm:text-3xl dark:text-slate-50'>
            {t('Webmaster Notes & Support Etiquette')}
          </h2>
          <p className='mt-2 text-sm leading-relaxed text-slate-600 sm:text-base dark:text-slate-400'>
            {t(
              'A few honest reminders from an independent solo-operated station so every crystal goes toward great stories.'
            )}
          </p>
        </AnimateInView>

        <div className='grid grid-cols-1 gap-5 md:grid-cols-3'>
          {/* 01 Trial & Dual Lines */}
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
                <Network aria-hidden='true' className='size-5' />
              </div>
              <span className='rounded border border-indigo-500/15 px-2 py-0.5 font-mono text-xs font-bold text-slate-500 tabular-nums dark:border-violet-300/15 dark:text-slate-400'>
                01
              </span>
            </div>
            <h3 className='text-base font-bold text-slate-900 sm:text-lg dark:text-slate-50'>
              {t('Try Small First · Main Line + Backup')}
            </h3>
            <p className='mt-2.5 text-xs leading-relaxed text-slate-600 sm:text-sm dark:text-slate-300'>
              {t(
                'Use the Hong Kong main endpoint (api.yuyanjia.top/v1) first, and switch to the Beijing backup (82.156.90.32:3010/v1) only when local routing jitters. Start with a small 10 CNY trial—top up gradually once you confirm everything feels smooth.'
              )}
            </p>
          </AnimateInView>

          {/* 02 Fluctuation vs Watering Down */}
          <AnimateInView
            animation='scale-in'
            delay={90}
            className='prophet-bento-card relative flex flex-col overflow-hidden rounded-2xl p-6'
          >
            <div
              aria-hidden='true'
              className='absolute inset-x-0 top-0 h-px bg-gradient-to-r from-transparent via-violet-400/70 to-transparent'
            />
            <div className='mb-4 flex items-center justify-between'>
              <div className='flex size-10 items-center justify-center rounded-xl border border-violet-500/25 bg-violet-500/10 text-violet-600 dark:text-violet-400'>
                <Sparkles aria-hidden='true' className='size-5' />
              </div>
              <span className='rounded border border-indigo-500/15 px-2 py-0.5 font-mono text-xs font-bold text-slate-500 tabular-nums dark:border-violet-300/15 dark:text-slate-400'>
                02
              </span>
            </div>
            <h3 className='text-base font-bold text-slate-900 sm:text-lg dark:text-slate-50'>
              {t('Upstream Fluctuation ≠ Watered-Down Models')}
            </h3>
            <p className='mt-2.5 text-xs leading-relaxed text-slate-600 sm:text-sm dark:text-slate-300'>
              {t(
                'Peak-hour compute contention can make an official model temporarily repetitive or forgetful. Asking “who are you” proves nothing because models cannot see backend IDs and simply guess from prompts—comparing across channels or opening a fresh chat is far more reliable. Eligible [aws] models also support self-service Empty-Reply Compensation in the console.'
              )}
            </p>
          </AnimateInView>

          {/* 03 Solo Station Support */}
          <AnimateInView
            animation='scale-in'
            delay={180}
            className='prophet-bento-card relative flex flex-col overflow-hidden rounded-2xl p-6'
          >
            <div
              aria-hidden='true'
              className='absolute inset-x-0 top-0 h-px bg-gradient-to-r from-transparent via-amber-400/75 to-transparent'
            />
            <div className='mb-4 flex items-center justify-between'>
              <div className='flex size-10 items-center justify-center rounded-xl border border-amber-500/25 bg-amber-500/10 text-amber-600 dark:text-amber-400'>
                <HeartHandshake aria-hidden='true' className='size-5' />
              </div>
              <span className='rounded border border-indigo-500/15 px-2 py-0.5 font-mono text-xs font-bold text-slate-500 tabular-nums dark:border-violet-300/15 dark:text-slate-400'>
                03
              </span>
            </div>
            <h3 className='text-base font-bold text-slate-900 sm:text-lg dark:text-slate-50'>
              {t('Solo Station · How to Report Issues')}
            </h3>
            <p className='mt-2.5 flex-1 text-xs leading-relaxed text-slate-600 sm:text-sm dark:text-slate-300'>
              {t(
                'This site is built and maintained solo by Benjielv; volunteer group admins have no backend permissions. Ask veteran players for basic client setup, and message the webmaster directly for top-up, refund, or persistent error issues with: error screenshot + timestamp + full model ID.'
              )}
            </p>
            <div className='mt-4 rounded-xl border border-rose-500/25 bg-rose-500/[0.08] px-3 py-2 text-xs font-semibold text-rose-800 dark:text-rose-200'>
              {t(
                'Never post your full sk- API Key in public group chats—keep your magic key safe!'
              )}
            </div>
          </AnimateInView>
        </div>
      </div>
    </section>
  )
}
