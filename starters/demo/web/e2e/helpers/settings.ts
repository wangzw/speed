// A settings control is named by its row's title and key, or by the key alone when the declaration has no title; match the name by the key it ends with, so a title added later does not change the locator.
export function settingControlName(key: string): RegExp {
  return new RegExp(`(?:^|\\s)${key.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}$`)
}
