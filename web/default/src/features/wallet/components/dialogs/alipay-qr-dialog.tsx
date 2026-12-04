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
import { useEffect, useRef, useState } from 'react'
import { Loader2 } from 'lucide-react'
import { QRCodeSVG } from 'qrcode.react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { Button } from '@/components/ui/button'
import { Dialog } from '@/components/dialog'
import { queryAlipayOrder, isApiSuccess } from '../../api'
import { formatCurrency } from '../../lib'

/** Order polling interval in milliseconds */
const ALIPAY_POLL_INTERVAL_MS = 3000
/** Stop polling after 15 minutes, matching the order timeout sent to Alipay */
const ALIPAY_POLL_TIMEOUT_MS = 15 * 60 * 1000

interface AlipayQrDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  qrCode: string
  tradeNo: string
  money: number
  onPaid: () => void
  onSwitchToPage: () => void
  switching?: boolean
}

export function AlipayQrDialog({
  open,
  onOpenChange,
  qrCode,
  tradeNo,
  money,
  onPaid,
  onSwitchToPage,
  switching,
}: AlipayQrDialogProps) {
  const { t } = useTranslation()
  const [expired, setExpired] = useState(false)
  const paidRef = useRef(false)

  useEffect(() => {
    if (!open || !tradeNo) return

    paidRef.current = false
    setExpired(false)
    const startedAt = Date.now()

    const timer = setInterval(async () => {
      if (paidRef.current) return

      if (Date.now() - startedAt > ALIPAY_POLL_TIMEOUT_MS) {
        clearInterval(timer)
        setExpired(true)
        return
      }

      try {
        const response = await queryAlipayOrder(tradeNo)
        if (!isApiSuccess(response) || !response.data) return

        if (response.data.status === 'success') {
          paidRef.current = true
          clearInterval(timer)
          toast.success(t('Payment received'))
          onOpenChange(false)
          onPaid()
        } else if (response.data.status === 'expired') {
          paidRef.current = true
          clearInterval(timer)
          setExpired(true)
        }
      } catch {
        // Transient poll failures are ignored; the next tick retries
      }
    }, ALIPAY_POLL_INTERVAL_MS)

    return () => clearInterval(timer)
  }, [open, tradeNo, onOpenChange, onPaid, t])

  return (
    <Dialog
      open={open}
      onOpenChange={onOpenChange}
      title={t('Alipay QR Payment')}
      description={t('Scan the QR code with Alipay to complete payment')}
      contentClassName='max-sm:w-[calc(100vw-1.5rem)] sm:max-w-[425px]'
      contentHeight='auto'
      footerClassName='grid grid-cols-2 gap-2 sm:flex'
      bodyClassName='space-y-4'
      footer={
        <>
          <Button
            variant='outline'
            onClick={() => onOpenChange(false)}
            disabled={switching}
          >
            {t('Cancel')}
          </Button>
          <Button onClick={onSwitchToPage} disabled={switching}>
            {switching && <Loader2 className='mr-2 h-4 w-4 animate-spin' />}
            {t('Pay via Alipay web page instead')}
          </Button>
        </>
      }
    >
      <div className='flex flex-col items-center gap-4 py-3'>
        <div className='rounded-lg border bg-white p-3'>
          <QRCodeSVG value={qrCode} size={176} />
        </div>

        <div className='flex items-center justify-between self-stretch text-sm'>
          <span className='text-muted-foreground'>{t('You Pay')}</span>
          <span className='text-lg font-semibold'>{formatCurrency(money)}</span>
        </div>

        <p className='text-muted-foreground text-center text-xs'>
          {t('Payment will be credited automatically after completion')}
        </p>

        {expired && (
          <p className='text-destructive text-center text-xs'>
            {t('Payment timed out, please try again')}
          </p>
        )}
      </div>
    </Dialog>
  )
}
