import type { ReactElement } from 'react'
import { OwnerTransferRequestsPage } from '@speed/account-ui'
import { useTranslation } from '@speed/i18n'
import { NOTIFICATION_UI_NAMESPACE } from '@speed/notification-ui'
import { useNavigate } from '@speed/route-kit'
import { setCurrentTenant } from '../chrome.js'
import {
  NOTIFICATIONS_PATH,
  ORGANIZATION_ADMIN_PROFILE_PATH,
  transferRequestPath,
} from '../paths.js'

export function TransferRequestPage({
  request,
}: {
  readonly request: string
}): ReactElement {
  const navigate = useNavigate()
  const { t } = useTranslation(NOTIFICATION_UI_NAMESPACE)
  return (
    <OwnerTransferRequestsPage
      request={request}
      requestHref={transferRequestPath}
      listHref={NOTIFICATIONS_PATH}
      listLabel={t('inbox.title')}
      onOpenOrganization={(tenant) => {
        setCurrentTenant(tenant)
        navigate(ORGANIZATION_ADMIN_PROFILE_PATH)
      }}
    />
  )
}
