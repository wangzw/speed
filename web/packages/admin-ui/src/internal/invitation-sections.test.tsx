import { createRef } from 'react'
import { describe, expect, it, vi } from 'vitest'
import { screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { DataTableColumn } from '@speed/ui-kit'
import type { AdminInvitation } from '../operations.js'
import { renderWithProviders } from '../../test-utils/render.js'
import type { InvitationLinkPanelProps } from './invitation-link-panel.js'
import {
  IssueInvitationSection,
  InvitationRecordsSection,
  useInvitationColumns,
} from './invitation-sections.js'
import zhCN from '../locales/zh-CN.json' with { type: 'json' }

const PENDING_INVITATION: AdminInvitation = {
  id: 'inv-pending',
  tenant: 'acme',
  email: 'pending@example.com',
  invited_by: 'acc-1',
  invited_by_name: 'Ada Lovelace',
  invited_by_username: 'ada',
  status: 'pending',
  state: 'pending',
  role: 'tenant-operator',
  created_at: '2026-11-01T10:00:00Z',
  expires_at: '2099-01-01T00:00:00Z',
  accepted_at: null,
  revoked_at: null,
  last_sent_at: '2026-11-01T10:00:00Z',
  send_count: 1,
}

const ISSUED_PANEL: InvitationLinkPanelProps = {
  email: 'someone@example.com',
  tenant: 'acme',
  value: 'https://example.test/invitations/token',
  valueKind: 'link',
  expiresAt: '2099-01-01T00:00:00Z',
  delivery: 'not_configured',
  onClose: vi.fn(),
}

const INVITATION_COLUMNS: readonly DataTableColumn<AdminInvitation>[] = [
  {
    id: 'email',
    header: zhCN.invitations.column.email,
    cell: (invitation) => invitation.email,
  },
]

function issueSection(issued: InvitationLinkPanelProps | null) {
  return renderWithProviders(
    <IssueInvitationSection
      email=""
      emailError={null}
      emailInputRef={createRef<HTMLInputElement>()}
      onEmailChange={() => undefined}
      expiryDays={7}
      onExpiryDaysChange={() => undefined}
      canManageRoles={false}
      roleOptions={[]}
      issueRole=""
      onIssueRoleChange={() => undefined}
      issueExplanation={undefined}
      issueBusy={false}
      issueOtherWritePending={false}
      roleCheck={{
        selected: false,
        pending: false,
        failed: false,
        unconfirmed: false,
        blocked: false,
        retry: () => undefined,
      }}
      onSubmit={() => undefined}
      outcome={{
        kind: 'success',
        message: '已向“someone@example.com”发出邀请',
      }}
      issued={issued}
    />,
  )
}

describe('InvitationSections', () => {
  it('lands the issue result under the issue form, above the one-time panel', () => {
    issueSection(ISSUED_PANEL)

    const submit = screen.getByRole('button', {
      name: zhCN.invitations.issue.submit,
    })
    const notice = screen.getByText('已向“someone@example.com”发出邀请')
    const title = screen.getByText(zhCN.invitations.issued.title)
    const panel = title.closest('[role="status"]')
    expect(panel).not.toBeNull()
    expect(
      submit.compareDocumentPosition(notice) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy()
    expect(
      notice.compareDocumentPosition(panel as Node) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy()
    expect(screen.getByText(zhCN.invitations.issued.risk)).toBeInTheDocument()
  })

  it('lands the record result under the invitation table', () => {
    renderWithProviders(
      <InvitationRecordsSection
        statusFilter="pending"
        onStatusFilterChange={() => undefined}
        pending={false}
        payload={[PENDING_INVITATION]}
        error={null}
        refreshing={false}
        noInvitations={false}
        onRetry={() => undefined}
        columns={INVITATION_COLUMNS}
        pagerKey="acme"
        pager={{
          page: 0,
          hasNext: false,
          busy: false,
          reading: false,
          onPrevious: () => undefined,
          onNext: () => undefined,
        }}
        outcome={{
          kind: 'success',
          message: '已向“pending@example.com”重发邀请',
        }}
      />,
    )

    const table = screen.getByRole('table')
    const notice = screen.getByText('已向“pending@example.com”重发邀请')
    expect(
      table.compareDocumentPosition(notice) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy()
  })

  it("shows the new organization's empty state when no invitation was ever sent", () => {
    renderWithProviders(
      <InvitationRecordsSection
        statusFilter="pending"
        onStatusFilterChange={() => undefined}
        pending={false}
        payload={[]}
        error={null}
        refreshing={false}
        noInvitations={true}
        onRetry={() => undefined}
        columns={INVITATION_COLUMNS}
        pagerKey="acme"
        pager={{
          page: 0,
          hasNext: false,
          busy: false,
          reading: false,
          onPrevious: () => undefined,
          onNext: () => undefined,
        }}
        outcome={null}
      />,
    )

    expect(screen.getByText(zhCN.invitations.empty.title)).toBeInTheDocument()
    expect(
      screen.getByText(zhCN.invitations.empty.description),
    ).toBeInTheDocument()
    expect(
      screen.queryByText(zhCN.invitations.empty.filteredTitle),
    ).toBeNull()
  })

  it('marks revoke as a danger-toned menu item and leaves resend plain', async () => {
    const user = userEvent.setup()
    function RecordsWithActions() {
      const columns = useInvitationColumns({
        issued: null,
        failedInvitation: null,
        invitationFailureText: null,
        writesPending: false,
        onResend: () => undefined,
        onRevoke: () => undefined,
      })
      return (
        <InvitationRecordsSection
          statusFilter="pending"
          onStatusFilterChange={() => undefined}
          pending={false}
          payload={[PENDING_INVITATION]}
          error={null}
          refreshing={false}
          noInvitations={false}
          onRetry={() => undefined}
          columns={columns}
          pagerKey="acme"
          pager={{
            page: 0,
            hasNext: false,
            busy: false,
            reading: false,
            onPrevious: () => undefined,
            onNext: () => undefined,
          }}
          outcome={null}
        />
      )
    }
    renderWithProviders(<RecordsWithActions />)

    await user.click(
      screen.getByRole('button', {
        name: zhCN.invitations.actionsAria.replace(
          '{{email}}',
          PENDING_INVITATION.email,
        ),
      }),
    )
    const revoke = await screen.findByRole('menuitem', {
      name: zhCN.invitations.revoke,
    })
    const resend = screen.getByRole('menuitem', {
      name: zhCN.invitations.resend,
    })
    expect(revoke.querySelector('svg')).not.toBeNull()
    expect(resend.querySelector('svg')).toBeNull()
  })
})
