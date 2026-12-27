import type { ReactElement } from 'react'
import type { NotificationMessage } from '@speed/api-sdk'
import { PendingOwnerTransferRequests } from '@speed/account-ui'
import { NotificationCenter } from '@speed/notification-ui'
import { useNavigate } from '@speed/route-kit'
import { transferRequestPath } from '../paths.js'

export function NotificationsPage(): ReactElement {
  const navigate = useNavigate()
  return (
    <NotificationCenter
      inbox={{
        lead: <PendingOwnerTransferRequests requestHref={transferRequestPath} />,
        onOpen: (message: NotificationMessage) => {
          if (message.link !== '') {
            navigate(message.link)
          }
        },
      }}
    />
  )
}
