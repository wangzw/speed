import { Fragment, type ReactElement, type ReactNode } from 'react'
import Box from '@mui/material/Box'
import Card from '@mui/material/Card'
import CardActionArea from '@mui/material/CardActionArea'
import Typography from '@mui/material/Typography'
import { featurePresence, useAuthState, useFeatureState } from '@speed/auth-core'
import { useTranslation } from '@speed/i18n'
import {
  presentDeclarations,
  useHasRoute,
  useRouteLinkProps,
} from '@speed/route-kit'
import { PageLayout, SectionCard } from '@speed/ui-kit'
import {
  adminShellRoutes,
  useAdminTarget,
} from '../admin-routes.js'
import { useOrganizationAdminAdmission } from '../organization-admin.js'
import { ACCOUNT_PATH, NOTIFICATIONS_PATH, ORGANIZATIONS_NEW_PATH } from '../paths.js'
import { DEMO_NAMESPACE } from '../resources.js'

type StartCard =
  | {
      readonly key: 'account' | 'notifications'
      readonly path: string
      readonly gate: 'direct' | 'route'
    }
  | {
      readonly key: 'admin'
      readonly gate: 'admin'
    }
  | {
      readonly key: 'organizationAdmin'
      readonly gate: 'organizationAdmin'
    }
  | {
      readonly key: 'createOrganization'
      readonly gate: 'createOrganization'
    }

const START_CARDS: readonly StartCard[] = [
  { key: 'account', path: ACCOUNT_PATH, gate: 'direct' },
  { key: 'createOrganization', gate: 'createOrganization' },
  { key: 'organizationAdmin', gate: 'organizationAdmin' },
  { key: 'admin', gate: 'admin' },
  { key: 'notifications', path: NOTIFICATIONS_PATH, gate: 'route' },
]

export function HomePage(): ReactElement {
  const { t } = useTranslation(DEMO_NAMESPACE)
  return (
    <PageLayout title={t('home.heading')}>
      <SectionCard flushContent>
        <Box
          sx={{
            display: 'grid',
            gridTemplateColumns: { '@': '1fr', '@sm': 'repeat(2, 1fr)' },
            gap: 2,
            p: { xs: 1.5, sm: 3 },
          }}
        >
          {START_CARDS.map((card) => (
            <StartCardTile key={card.key} card={card} />
          ))}
        </Box>
      </SectionCard>
    </PageLayout>
  )
}

function StartCardTile({
  card,
}: {
  readonly card: StartCard
}): ReactElement | null {
  if (card.gate === 'admin') {
    return <AdminStartCard />
  }
  if (card.gate === 'organizationAdmin') {
    return <OrganizationAdminStartCard />
  }
  if (card.gate === 'createOrganization') {
    return <CreateOrganizationStartCard />
  }
  if (card.gate === 'route') {
    return <RouteStartCard card={card} />
  }
  return <StartCardView card={card} />
}

function RouteStartCard({
  card,
}: {
  readonly card: { readonly key: StartCard['key']; readonly path: string }
}): ReactElement | null {
  const offered = useHasRoute(card.path)
  if (!offered) {
    return null
  }
  return <StartCardView card={card} />
}

function AdminStartCard(): ReactElement | null {
  const presence = featurePresence(useFeatureState())
  const target = useAdminTarget(
    presentDeclarations(adminShellRoutes, presence),
  )
  if (target === null) {
    return null
  }
  return <StartCardView card={{ key: 'admin', path: target }} />
}

const PAGE_LIST_SLOT = '\uE000pages\uE001'
const PAGE_LABEL_SLOT_PREFIX = '\uE000page:'
const PAGE_LABEL_SLOT_SUFFIX = '\uE001'

function OrganizationAdminPageList({
  pages,
  language,
}: {
  readonly pages: readonly ReactNode[]
  readonly language: string
}): ReactElement {
  const { t } = useTranslation(DEMO_NAMESPACE)
  const placeholders = pages.map(
    (_, index) => `${PAGE_LABEL_SLOT_PREFIX}${index}${PAGE_LABEL_SLOT_SUFFIX}`,
  )
  const pageByPlaceholder = new Map(
    placeholders.map((placeholder, index) => [placeholder, pages[index]]),
  )
  const parts = new Intl.ListFormat(language, {
    style: 'long',
    type: 'conjunction',
  }).formatToParts(placeholders)
  const sentence = t('home.cards.organizationAdmin.description', {
    pages: PAGE_LIST_SLOT,
  })
  const [before, after = ''] = sentence.split(PAGE_LIST_SLOT)
  return (
    <>
      {before}
      {parts.map((part, index) => (
        <Fragment key={`${part.type}-${index}`}>
          {part.type === 'element'
            ? pageByPlaceholder.get(part.value)
            : part.value}
        </Fragment>
      ))}
      {after}
    </>
  )
}

function OrganizationAdminStartCard(): ReactElement | null {
  const { t, i18n } = useTranslation(DEMO_NAMESPACE)
  const admission = useOrganizationAdminAdmission()
  if (admission.status === 'refused') {
    return (
      <StartCardView
        card={{ key: 'organizationAdmin', path: admission.target }}
        description={t(`organization.refused.${admission.reason}.description`)}
      />
    )
  }
  if (admission.status !== 'allowed') {
    return null
  }
  return (
    <StartCardView
      card={{ key: 'organizationAdmin', path: admission.target }}
      description={
        <OrganizationAdminPageList
          pages={admission.children.map((item) => item.label)}
          language={i18n.language}
        />
      }
    />
  )
}

function CreateOrganizationStartCard(): ReactElement | null {
  const offered = useHasRoute(ORGANIZATIONS_NEW_PATH)
  const snapshot = useAuthState()
  if (
    !offered ||
    snapshot.state !== 'authenticated' ||
    snapshot.impersonating
  ) {
    return null
  }
  return (
    <StartCardView
      card={{ key: 'createOrganization', path: ORGANIZATIONS_NEW_PATH }}
    />
  )
}

function StartCardView({
  card,
  description,
}: {
  readonly card: {
    readonly key: StartCard['key']
    readonly path: string
  }
  readonly description?: ReactNode
}): ReactElement {
  const { t } = useTranslation(DEMO_NAMESPACE)
  const link = useRouteLinkProps(card.path)
  return (
    <Card variant="outlined" sx={{ height: '100%', overflow: 'visible' }}>
      <CardActionArea
        component="a"
        href={link.href}
        onClick={link.onClick}
        sx={{
          display: 'flex',
          flexDirection: 'column',
          alignItems: 'flex-start',
          gap: 1,
          p: { xs: 2, sm: 2.5 },
          height: '100%',
          borderRadius: 'inherit',
          overflow: 'hidden',
        }}
      >
        <Typography component="h2" variant="h6">
          {t(`home.cards.${card.key}.title`)}
        </Typography>
        <Typography variant="body2" color="text.secondary">
          {description ?? t(`home.cards.${card.key}.description`)}
        </Typography>
      </CardActionArea>
    </Card>
  )
}
