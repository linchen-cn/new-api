/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { useState, useCallback } from 'react'
import i18next from 'i18next'
import { toast } from 'sonner'

import { requestAlipayPayment, isApiSuccess } from '../api'
import { PAYMENT_TYPES } from '../constants'
import type { AlipayChannel, AlipayPaymentData } from '../types'

export type AlipayPaymentResult =
  | { kind: 'qr'; payload: AlipayPaymentData }
  | { kind: 'redirect'; payload: AlipayPaymentData }
  | null

function isMobileUserAgent(): boolean {
  if (typeof navigator === 'undefined') {
    return false
  }
  return /Android|iPhone|iPad|iPod|Mobile/i.test(navigator.userAgent)
}

function resolveChannel(channel: AlipayChannel | 'auto'): AlipayChannel {
  if (channel !== 'auto') {
    return channel
  }
  return isMobileUserAgent() ? 'wap' : 'qr'
}

function isSafeHttpUrl(value: string): boolean {
  try {
    const url = new URL(value)
    return url.protocol === 'http:' || url.protocol === 'https:'
  } catch {
    return false
  }
}

/**
 * Hook for the Alipay direct payment flow.
 *
 * Desktop defaults to the face-to-face QR channel so the page can display a
 * QR code and poll the order status; mobile defaults to the wap channel and
 * redirects to Alipay. Callers pass `page` to force the desktop redirect flow.
 */
export function useAlipayPayment() {
  const [processing, setProcessing] = useState(false)

  const processAlipayPayment = useCallback(
    async (
      topupAmount: number,
      channel: AlipayChannel | 'auto' = 'auto'
    ): Promise<AlipayPaymentResult> => {
      setProcessing(true)

      try {
        const resolvedChannel = resolveChannel(channel)

        const response = await requestAlipayPayment({
          amount: Math.floor(topupAmount),
          payment_method: PAYMENT_TYPES.ALIPAY_DIRECT,
          channel: resolvedChannel,
        })

        if (!isApiSuccess(response) || !response.data) {
          toast.error(response.message || i18next.t('Payment request failed'))
          return null
        }

        if (response.data.qr_code) {
          return { kind: 'qr', payload: response.data }
        }

        const payLink = response.data.pay_link
        if (payLink) {
          if (!isSafeHttpUrl(payLink)) {
            toast.error(i18next.t('Invalid payment redirect URL'))
            return null
          }
          toast.success(i18next.t('Redirecting to payment page...'))
          window.location.href = payLink
          return { kind: 'redirect', payload: response.data }
        }

        toast.error(i18next.t('Payment request failed'))
        return null
      } catch {
        toast.error(i18next.t('Payment request failed'))
        return null
      } finally {
        setProcessing(false)
      }
    },
    []
  )

  return { processing, processAlipayPayment }
}
