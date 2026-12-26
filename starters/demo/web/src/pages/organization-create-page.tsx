import type { ReactElement } from 'react'
import {
  OrganizationCreatePage,
  type CreatedOrganization,
  type OrganizationCreateSubmission,
} from '@speed/org-create-ui'
import { useAuthState } from '@speed/auth-core'
import { useTranslation } from '@speed/i18n'
import { useNavigate } from '@speed/route-kit'
import { orgCreateCreate, useAuthnProfileGet } from '../app-api/index.js'
import { useAppNotice } from '../app-notice.js'
import { setCurrentTenant, setTenantName } from '../chrome.js'
import { ORGANIZATION_ADMIN_PROFILE_PATH } from '../paths.js'
import { DEMO_NAMESPACE } from '../resources.js'
import { loadSelfTenants } from '../tenant-self.js'

function useAccountName(): string | undefined {
  const snapshot = useAuthState()
  const profile = useAuthnProfileGet()
  const displayName =
    snapshot.state === 'authenticated'
      ? (snapshot.principal?.display_name.trim() ?? '')
      : ''
  if (displayName !== '') {
    return displayName
  }
  return (profile.data?.identifiers ?? []).find(
    (identifier) => identifier.kind === 'username',
  )?.value
}

export function OrganizationCreateRoute(): ReactElement {
  const navigate = useNavigate()
  const { t } = useTranslation(DEMO_NAMESPACE)
  const notice = useAppNotice()
  const accountName = useAccountName()
  const breadcrumbs =
    accountName === undefined
      ? undefined
      : [{ label: accountName }, { label: t('organization.create') }]
  return (
    <OrganizationCreatePage
      breadcrumbs={breadcrumbs}
      createOrganization={async (
        submission: OrganizationCreateSubmission,
      ): Promise<CreatedOrganization> => {
        const answer = await orgCreateCreate({
          name: submission.name,
          display_name: submission.displayName,
          ...(submission.description === ''
            ? {}
            : { description: submission.description }),
        })
        const tenant = answer.tenant
        return {
          name: tenant.name,
          displayName: tenant.display_name,
          description: tenant.description,
        }
      }}
      onCreated={async (created: CreatedOrganization) => {
        setTenantName(created.name, 'business')
        setCurrentTenant(created.name)
        const state = await loadSelfTenants()
        if (state.failed) {
          throw { code: 'client.network' }
        }
        notice.announce(
          t('organization.created', { name: created.displayName }),
          ORGANIZATION_ADMIN_PROFILE_PATH,
        )
      }}
      successHref={ORGANIZATION_ADMIN_PROFILE_PATH}
      onNavigate={navigate}
    />
  )
}
