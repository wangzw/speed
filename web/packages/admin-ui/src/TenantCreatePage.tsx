/**
 * TenantCreatePage renders the platform console's standalone organization
 * registration form from the shared @speed/org-create-ui form in platform mode.
 * A landed registration is handed to `onCreated`, or navigates to its detail.
 */

import { useEffect, useRef, useState } from 'react'
import Box from '@mui/material/Box'
import {
  errorCodeOf,
  SectionCard,
  useWriteFeedback,
} from '@speed/ui-kit'
import {
  EMPTY_ORGANIZATION_CREATE_VALUES,
  OrganizationCreateForm,
  nameViolation,
  normalizeOrganizationCreateValues,
  validateOrganizationCreateValues,
} from '@speed/org-create-ui'
import type {
  OrganizationCreateField,
  OrganizationCreateValues,
  OrganizationCreateViolations,
} from '@speed/org-create-ui'
import { AdminPageHeader } from './internal/page-header.js'
import { setLandingNotice } from './internal/landing-notice.js'
import { useAdminNavigate } from './internal/navigation.js'
import { useAdminUiTranslation } from './internal/translation.js'
import {
  useFailureScroll,
  WriteFeedbackRegion,
} from './internal/write-feedback.js'
import { useAdminOperations } from './operations.js'
import type { AdminTenant } from './operations.js'
import { displayNameOf } from './TenantProfileFields.js'

const TENANT_CONFLICT_CODE = 'tenant.conflict'

type NameConflictViolation = 'nameTaken' | 'nameRetired'

/** Props of TenantCreatePage: the roster path and the host's created-tenant hook. */
export interface TenantCreatePageProps {
  /**
   * The roster's matched path; the breadcrumb and the post-registration
   * detail link are built from it. Absent, the page still registers but
   * cannot navigate to the new tenant on its own.
   */
  readonly basePath?: string
  /**
   * Host hand-off for a landed registration. Supplying it replaces the
   * page's own detail navigation.
   */
  readonly onCreated?: (tenant: AdminTenant) => void
}

function visibleViolations(
  values: OrganizationCreateValues,
  submitted: boolean,
  all: OrganizationCreateViolations,
): OrganizationCreateViolations {
  if (submitted) {
    return all
  }
  if (values.name.trim() === '') {
    return {}
  }
  const name = nameViolation(values.name)
  return name === undefined ? {} : { name }
}

/**
 * TenantCreatePage registers an organization from the platform console and
 * hands the result to `onCreated` or navigates to its detail page.
 */
export function TenantCreatePage({
  basePath,
  onCreated,
}: TenantCreatePageProps) {
  const { t } = useAdminUiTranslation()
  const operations = useAdminOperations()
  const createTenant = operations.useCreateTenant()
  const navigate = useAdminNavigate()
  const feedback = useWriteFeedback()
  const regionRef = useFailureScroll(feedback.outcome)
  const [values, setValues] = useState<OrganizationCreateValues>(
    EMPTY_ORGANIZATION_CREATE_VALUES,
  )
  const [submitted, setSubmitted] = useState(false)
  const [probeName, setProbeName] = useState<string | undefined>(undefined)
  const [probing, setProbing] = useState(false)
  const [nameConflict, setNameConflict] =
    useState<NameConflictViolation | null>(null)
  const [focusRequest, setFocusRequest] = useState(0)
  const formRef = useRef<HTMLDivElement>(null)
  const probeTenant = operations.useTenant({ name: probeName })

  useEffect(() => {
    if (focusRequest === 0) {
      return
    }
    formRef.current
      ?.querySelector<HTMLElement>('input[aria-invalid="true"]')
      ?.focus()
  }, [focusRequest])

  useEffect(() => {
    if (probeName === undefined) {
      return
    }
    if (probeTenant.data !== undefined) {
      setNameConflict(
        probeTenant.data.status === 'deleted' ? 'nameRetired' : 'nameTaken',
      )
      setProbing(false)
      setFocusRequest((count) => count + 1)
      return
    }
    if (probeTenant.isError) {
      setNameConflict('nameTaken')
      setProbing(false)
      setFocusRequest((count) => count + 1)
    }
  }, [probeName, probeTenant.data, probeTenant.isError])

  const change = (field: OrganizationCreateField, value: string) => {
    setValues((current) => ({ ...current, [field]: value }))
    if (field === 'name') {
      setNameConflict(null)
      setProbeName(undefined)
      setProbing(false)
    }
  }

  const normalized = normalizeOrganizationCreateValues(values)
  const clientViolations = visibleViolations(
    values,
    submitted,
    validateOrganizationCreateValues(normalized, 'platform'),
  )
  const violations: OrganizationCreateViolations =
    nameConflict !== null &&
    clientViolations.name === undefined &&
    normalized.name === probeName
      ? { ...clientViolations, name: nameConflict }
      : clientViolations

  const submit = () => {
    setSubmitted(true)
    setNameConflict(null)
    setProbeName(undefined)
    if (feedback.pending || probing) {
      return
    }
    if (
      Object.keys(
        validateOrganizationCreateValues(normalized, 'platform'),
      ).length > 0
    ) {
      return
    }
    void feedback.run(async () => {
      let created: AdminTenant
      try {
        created = await createTenant.mutateAsync(normalized)
      } catch (error) {
        if (errorCodeOf(error) === TENANT_CONFLICT_CODE) {
          setProbing(true)
          setProbeName(normalized.name)
          return null
        }
        throw error
      }
      const message = t('tenants.registered', {
        name: displayNameOf(created.display_name, created.name),
      })
      if (onCreated !== undefined) {
        onCreated(created)
      } else {
        setLandingNotice(created.name, message)
        if (basePath !== undefined) {
          const href = `${basePath}/${encodeURIComponent(created.name)}`
          if (navigate === undefined) {
            window.location.assign(href)
          } else {
            navigate(href)
          }
        }
      }
      return message
    })
  }

  const crumbs = [
    { label: t('shell.title') },
    ...(basePath === undefined
      ? [{ label: t('tenants.title') }]
      : [{ label: t('tenants.title'), href: basePath }]),
    { label: t('tenants.create.title') },
  ]

  return (
    <Box>
      <AdminPageHeader
        title={t('tenants.create.title')}
        breadcrumbs={crumbs}
        sx={{ mb: 2 }}
      />
      <SectionCard>
        <div ref={formRef}>
          <OrganizationCreateForm
            mode="platform"
            values={values}
            onChange={change}
            violations={violations}
            disabled={feedback.pending || probing}
            pending={feedback.pending || probing}
            submitLabel={t('tenants.create.submit')}
            onSubmit={submit}
          />
        </div>
        <Box ref={regionRef} sx={{ mt: 2 }}>
          <WriteFeedbackRegion outcome={feedback.outcome} />
        </Box>
      </SectionCard>
    </Box>
  )
}
