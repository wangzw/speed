/** Shared member-panel test helpers for the members pages. */

import { screen, within } from '@testing-library/react'
import type userEvent from '@testing-library/user-event'
import { uiKitResources } from '@speed/ui-kit'
import zhCN from '../src/locales/zh-CN.json' with { type: 'json' }
import { fill } from './accounts-page.js'

/** The UI-kit strings the confirmation tests read from the Chinese bundle. */
export const uiKitZh = uiKitResources['zh-CN'] as unknown as {
  readonly confirmDialog: {
    readonly title: string
    readonly acknowledgeRequired: string
  }
}

/** The member fields a row control or panel title derives its label from. */
export interface MemberPanelTarget {
  readonly display_name: string
  readonly username: string
}

/** The composed member label a control or notice names the member by. */
export function memberIdentityLabel(
  displayName: string,
  username: string,
): string {
  return username === '' ? displayName : `${displayName} (${username})`
}

/** The accessible name of the row's manage control. */
export function manageAriaOf(target: MemberPanelTarget): string {
  return fill(zhCN.members.manageAria, {
    name: memberIdentityLabel(target.display_name, target.username),
  })
}

/** The row's manage control for the target member. */
export function manageButtonOf(target: MemberPanelTarget): HTMLElement {
  return screen.getByRole('button', { name: manageAriaOf(target) })
}

/** The member panel's accessible title. */
export function panelNameOf(target: MemberPanelTarget): string {
  if (target.display_name !== '') {
    return target.display_name
  }
  return target.username === ''
    ? zhCN.common.accountUnavailable
    : target.username
}

/** Opens the target member's management panel through its row control. */
export async function openMemberPanel(
  user: ReturnType<typeof userEvent.setup>,
  target: MemberPanelTarget,
): Promise<HTMLElement> {
  await user.click(manageButtonOf(target))
  return screen.findByRole('dialog', { name: panelNameOf(target) })
}

/**
 * Confirms removal inside an already-open member panel: opens the removal
 * dialog, ticks the irreversible-action acknowledgement and confirms.
 */
export async function confirmMemberRemoval(
  user: ReturnType<typeof userEvent.setup>,
  panel: HTMLElement,
): Promise<void> {
  await user.click(
    within(panel).getByRole('button', { name: zhCN.members.remove }),
  )
  await user.click(
    await screen.findByRole('checkbox', {
      name: zhCN.common.acknowledgeIrreversible,
    }),
  )
  await user.click(
    screen.getByRole('button', { name: zhCN.members.removeConfirm }),
  )
}

/** Opens the target member's panel and confirms its removal. */
export async function removeMemberThroughPanel(
  user: ReturnType<typeof userEvent.setup>,
  target: MemberPanelTarget,
): Promise<void> {
  const panel = await openMemberPanel(user, target)
  await confirmMemberRemoval(user, panel)
}
