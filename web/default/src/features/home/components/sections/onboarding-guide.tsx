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
import { KeyRound, Lightbulb, TriangleAlert } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { ProphetLogo } from '@/assets/prophet-logo'
import { AnimateInView } from '@/components/animate-in-view'

import { PROPHET_EXTERNAL_LINKS } from '../../constants'

const BADGE_WORD_CLASS =
  'rounded-md border border-indigo-500/25 bg-indigo-500/10 px-2 py-0.5 font-semibold text-indigo-800 dark:border-violet-400/30 dark:bg-indigo-500/15 dark:text-indigo-100'

const BADGE_LINK_CLASS = `${BADGE_WORD_CLASS} inline-flex items-center transition-colors hover:border-indigo-500/45 hover:bg-indigo-500/20`

export function OnboardingGuide() {
  const { t } = useTranslation()

  return (
    <section
      id='section-onboarding'
      className='relative z-10 px-5 py-12 sm:px-6 md:py-16'
    >
      <div className='mx-auto grid max-w-6xl grid-cols-1 items-stretch gap-6 lg:grid-cols-2'>
        {/* Step 1: Get API Key */}
        <AnimateInView
          animation='fade-up'
          delay={0}
          className='prophet-bento-card relative flex flex-col overflow-hidden rounded-2xl p-6 sm:p-8'
        >
          <div
            aria-hidden='true'
            className='absolute inset-x-0 top-0 h-px bg-gradient-to-r from-transparent via-indigo-400/70 to-transparent'
          />

          <div className='mb-6 flex items-center justify-between gap-3'>
            <div className='flex items-center gap-3.5'>
              <div
                aria-hidden='true'
                className='flex size-11 items-center justify-center rounded-xl border border-indigo-500/25 bg-indigo-500/10 text-indigo-600 dark:text-indigo-400'
              >
                <KeyRound className='size-5' strokeWidth={1.8} />
              </div>
              <h2 className='text-lg font-bold tracking-tight text-slate-900 sm:text-xl dark:text-slate-50'>
                {t('Get API Key (Token)')}
              </h2>
            </div>
            <span className='rounded-md border border-indigo-500/15 px-2.5 py-1 text-xs font-medium text-slate-500 dark:border-violet-300/15 dark:text-slate-400'>
              {t('Step 1')}
            </span>
          </div>

          <ol className='mb-7 flex-grow space-y-4'>
            <li className='flex items-start gap-3.5 text-sm leading-relaxed text-slate-600 dark:text-slate-300'>
              <span className='mt-0.5 flex size-6 shrink-0 items-center justify-center rounded-full border border-indigo-500/30 bg-indigo-500/15 text-xs font-bold text-indigo-600 dark:text-indigo-300'>
                1
              </span>
              <span>
                {t('Enter the console and open the')}{' '}
                <Link to='/keys' className={BADGE_LINK_CLASS}>
                  {t('Token Management')}
                </Link>{' '}
                {t('menu.')}
              </span>
            </li>
            <li className='flex items-start gap-3.5 text-sm leading-relaxed text-slate-600 dark:text-slate-300'>
              <span className='mt-0.5 flex size-6 shrink-0 items-center justify-center rounded-full border border-indigo-500/30 bg-indigo-500/15 text-xs font-bold text-indigo-600 dark:text-indigo-300'>
                2
              </span>
              <span>
                {t('Click')}{' '}
                <b className={BADGE_WORD_CLASS}>{t('Add Token')}</b>
                {t(', to create a new key.')}
              </span>
            </li>
            <li className='flex items-start gap-3.5 text-sm leading-relaxed text-slate-600 dark:text-slate-300'>
              <span className='mt-0.5 flex size-6 shrink-0 items-center justify-center rounded-full border border-indigo-500/30 bg-indigo-500/15 text-xs font-bold text-indigo-600 dark:text-indigo-300'>
                3
              </span>
              <span>
                {t('Fill in a name and make sure to check')}{' '}
                <b className={BADGE_WORD_CLASS}>{t('Unlimited Allowance')}</b>
                {t('.')}
              </span>
            </li>
            <li className='flex items-start gap-3.5 text-sm leading-relaxed text-slate-600 dark:text-slate-300'>
              <span className='mt-0.5 flex size-6 shrink-0 items-center justify-center rounded-full border border-indigo-500/30 bg-indigo-500/15 text-xs font-bold text-indigo-600 dark:text-indigo-300'>
                4
              </span>
              <span>
                {t('Click save and copy the generated')}{' '}
                <b className={BADGE_WORD_CLASS}>API Key</b>
                {t('.')}
              </span>
            </li>
          </ol>

          <div className='mt-auto flex items-start gap-3 rounded-xl border border-red-500/25 bg-red-100/70 p-4 text-red-900 dark:border-red-400/25 dark:bg-red-500/10 dark:text-red-200'>
            <TriangleAlert
              aria-hidden='true'
              className='mt-0.5 size-5 shrink-0 text-rose-600 dark:text-rose-400'
            />
            <p className='text-xs leading-relaxed sm:text-sm'>
              {t(
                'Please keep your API Key safe and never leak it to anyone outside the Defense Against the Dark Arts classroom!'
              )}
            </p>
          </div>
        </AnimateInView>

        {/* Step 2: Prophet Crystal Top-up */}
        <AnimateInView
          animation='fade-up'
          delay={120}
          className='prophet-bento-card relative flex flex-col overflow-hidden rounded-2xl p-6 sm:p-8'
        >
          <div
            aria-hidden='true'
            className='absolute inset-x-0 top-0 h-px bg-gradient-to-r from-transparent via-amber-400/70 to-transparent'
          />

          <div className='mb-4 flex items-center justify-between gap-3'>
            <div className='flex items-center gap-3.5'>
              <div
                aria-hidden='true'
                className='flex size-11 items-center justify-center rounded-xl border border-violet-500/25 bg-gradient-to-br from-violet-500/15 to-amber-500/15'
              >
                <ProphetLogo className='size-6' />
              </div>
              <h2 className='text-lg font-bold tracking-tight text-slate-900 sm:text-xl dark:text-slate-50'>
                {t('Prophet Crystal Top-up')}
              </h2>
            </div>
            <span className='rounded-md border border-indigo-500/15 px-2.5 py-1 text-xs font-medium text-slate-500 dark:border-violet-300/15 dark:text-slate-400'>
              {t('Step 2')}
            </span>
          </div>

          <p className='mb-5 text-xs leading-relaxed text-slate-600 sm:text-sm dark:text-slate-400'>
            {t(
              'Site quota is separate from in-game coins, monthly passes, or unlock codes. Please redeem a code to obtain API magic quota:'
            )}
          </p>

          <ol className='mb-7 flex-grow space-y-3.5'>
            <li className='flex items-start gap-3.5 text-sm leading-relaxed text-slate-600 dark:text-slate-300'>
              <span className='mt-0.5 flex size-6 shrink-0 items-center justify-center rounded-full border border-violet-500/30 bg-violet-500/15 text-xs font-bold text-violet-600 dark:text-violet-300'>
                1
              </span>
              <span>
                {t('Enter the console and open the')}{' '}
                <Link to='/wallet' className={BADGE_LINK_CLASS}>
                  {t('Wallet')}
                </Link>{' '}
                {t('page.')}
              </span>
            </li>
            <li className='flex items-start gap-3.5 text-sm leading-relaxed text-slate-600 dark:text-slate-300'>
              <span className='mt-0.5 flex size-6 shrink-0 items-center justify-center rounded-full border border-violet-500/30 bg-violet-500/15 text-xs font-bold text-violet-600 dark:text-violet-300'>
                2
              </span>
              <span>
                {t('Click below the input field on')}{' '}
                <b className={BADGE_WORD_CLASS}>{t('Buy Redemption Code')}</b>
                {t('.')}
              </span>
            </li>
            <li className='flex items-start gap-3.5 text-sm leading-relaxed text-slate-600 dark:text-slate-300'>
              <span className='mt-0.5 flex size-6 shrink-0 items-center justify-center rounded-full border border-violet-500/30 bg-violet-500/15 text-xs font-bold text-violet-600 dark:text-violet-300'>
                3
              </span>
              <span>
                {t('Select the')}{' '}
                <b className={BADGE_WORD_CLASS}>{t('API Site Top-up')}</b>{' '}
                {t('category for self-service checkout.')}
              </span>
            </li>
            <li className='flex items-start gap-3.5 text-sm leading-relaxed text-slate-600 dark:text-slate-300'>
              <span className='mt-0.5 flex size-6 shrink-0 items-center justify-center rounded-full border border-violet-500/30 bg-violet-500/15 text-xs font-bold text-violet-600 dark:text-violet-300'>
                4
              </span>
              <span>
                {t(
                  'Return to the wallet page and enter the redemption code to top up.'
                )}
              </span>
            </li>
          </ol>

          <div className='mt-auto flex items-start gap-3 rounded-xl border border-amber-500/30 bg-amber-100/75 p-4 text-amber-950 dark:border-amber-400/28 dark:bg-amber-500/10 dark:text-amber-100'>
            <Lightbulb
              aria-hidden='true'
              className='mt-0.5 size-5 shrink-0 text-amber-600 dark:text-amber-400'
            />
            <p className='text-xs leading-relaxed sm:text-sm'>
              <b className='font-bold'>{t('Direct-purchase key')}</b>{' '}
              {t('(non-site top-up) users can visit the')}{' '}
              <a
                href={PROPHET_EXTERNAL_LINKS.BALANCE_CHECKER}
                target='_blank'
                rel='noopener noreferrer'
                className='font-bold text-amber-700 underline decoration-amber-500/60 underline-offset-4 transition-colors hover:text-amber-600 dark:text-amber-300 dark:hover:text-amber-200'
              >
                {t('Standalone Balance Terminal')} ↗
              </a>{' '}
              {t('to check balance and usage logs.')}
            </p>
          </div>
        </AnimateInView>
      </div>
    </section>
  )
}
