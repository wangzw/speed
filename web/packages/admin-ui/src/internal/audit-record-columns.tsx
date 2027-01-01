/**
 * The column declaration the audit query page and the dashboard's recent
 * activity share: time, action with its object on a second line, actor and outcome.
 */

import Box from '@mui/material/Box'
import Typography from '@mui/material/Typography'
import { CopyButton, LONG_TEXT_COLUMN_MAX_WIDTH, primaryColumnMaxWidthSx } from '@speed/ui-kit'
import type { DataTableColumn } from '@speed/ui-kit'
import { AuditActorIdentity, AuditObjectIdentity } from './account-identity.js'
import { AuditOutcome } from './audit-outcome.js'
import {
  EMPTY_VOCABULARY,
  type AuditVocabularyLookup,
} from './audit-vocabulary.js'
import { AdminLink } from './navigation.js'
import type { AdminAuditRecord } from '../operations.js'

/** The translated header of each audit-record column. */
export interface AuditRecordColumnHeaders {
  readonly time: string
  readonly action: string
  readonly actor: string
  readonly outcome: string
}

/** What a page supplies to build the shared audit-record columns. */
export interface AuditRecordColumnsOptions {
  readonly headers: AuditRecordColumnHeaders
  /** Formats the record's time for display; an empty result renders nothing. */
  readonly formatTime: (occurredAt: string) => string
  /** The detail link of a record; undefined renders the action as plain text. */
  readonly detailHref?: (record: AdminAuditRecord) => string | undefined
  /** Resolves readable action titles and outcome tones; omitted resolves no terms. */
  readonly vocabulary?: AuditVocabularyLookup
}

/**
 * Returns the time, action, actor and outcome columns. The action cell holds the
 * action line (a readable title before the recorded value when one exists, a
 * link when `detailHref` answers, followed by its copy control), the object below
 * it, and, in a container narrower than `sm`, the outcome tag of a failed record,
 * because the outcome column is hidden there.
 */
export function auditRecordColumns({
  headers,
  formatTime,
  detailHref,
  vocabulary = EMPTY_VOCABULARY,
}: AuditRecordColumnsOptions): DataTableColumn<AdminAuditRecord>[] {
  return [
    {
      id: 'time',
      header: headers.time,
      cellWrap: 'nowrap',
      cell: (record) => formatTime(record.occurred_at) || null,
    },
    {
      id: 'action',
      header: headers.action,
      cell: (record) => {
        const href = detailHref?.(record)
        const title = vocabulary.actionDisplayName(record.action)
        const actionLine =
          title === undefined ? (
            href === undefined ? (
              record.action
            ) : (
              <AdminLink href={href}>{record.action}</AdminLink>
            )
          ) : (
            <>
              {href === undefined ? (
                title
              ) : (
                <AdminLink href={href}>{title}</AdminLink>
              )}{' '}
              <Box
                component="span"
                sx={(theme) => ({
                  color: 'text.secondary',
                  fontFamily: theme.typography.fontFamilyMono,
                })}
              >
                {record.action}
              </Box>
            </>
          )
        return (
          <Box sx={{ display: 'flex', flexDirection: 'column', rowGap: 0.25, minWidth: 0 }}>
            <Box
              sx={{
                display: 'flex',
                alignItems: 'flex-start',
                columnGap: 0.5,
                ...primaryColumnMaxWidthSx,
                // The cap sets the width the column asks for; the line fills any wider one.
                minWidth: '100%',
              }}
            >
              <Typography
                variant="body2"
                noWrap
                title={
                  title === undefined ? record.action : `${title} ${record.action}`
                }
                sx={{ minWidth: 0 }}
              >
                {actionLine}
              </Typography>
              <CopyButton value={record.action} pinned />
            </Box>
            {record.object !== '' && (
              <Typography
                variant="caption"
                color="text.secondary"
                sx={{ whiteSpace: 'normal', overflowWrap: 'anywhere' }}
              >
                <AuditObjectIdentity object={record.object} />
              </Typography>
            )}
            {vocabulary.isFailureOutcome(record.outcome) && (
              <Box sx={{ display: { '@': 'block', '@sm': 'none' } }}>
                <AuditOutcome value={record.outcome} vocabulary={vocabulary} />
              </Box>
            )}
          </Box>
        )
      },
    },
    {
      id: 'actor',
      header: headers.actor,
      priority: 'medium',
      cellWrap: 'nowrap',
      contentMaxWidth: LONG_TEXT_COLUMN_MAX_WIDTH,
      cell: (record) => (
        <AuditActorIdentity
          account={record.actor}
          actorKind={record.actor_kind}
        />
      ),
    },
    {
      id: 'outcome',
      header: headers.outcome,
      priority: 'high',
      cellWrap: 'nowrap',
      cell: (record) => (
        <AuditOutcome value={record.outcome} vocabulary={vocabulary} />
      ),
    },
  ]
}
