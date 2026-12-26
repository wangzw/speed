import { describe, expect, it } from 'vitest'
import { formatDuration } from './duration.js'

describe('formatDuration', () => {
  it.each([
    { language: 'zh-CN', seconds: 300, text: '5分钟' },
    { language: 'zh-CN', seconds: 60, text: '1分钟' },
    { language: 'zh-CN', seconds: 90, text: '90秒钟' },
    { language: 'en-US', seconds: 300, text: '5 minutes' },
    { language: 'en-US', seconds: 60, text: '1 minute' },
    { language: 'en-US', seconds: 90, text: '90 seconds' },
  ])('writes $seconds seconds in $language as $text', ({ language, seconds, text }) => {
    expect(formatDuration(seconds, language)).toBe(text)
  })
})
