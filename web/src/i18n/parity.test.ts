import { describe, expect, it } from 'vitest'
import { DICTIONARIES } from '@/i18n'

/**
 * Both languages are hand-written dictionaries. A key added to one and not the
 * other silently falls back to the key itself in the UI, which only a human
 * reading that screen would notice. This test is the mechanical version of that
 * review rule.
 */
describe('i18n dictionary parity', () => {
  const languages = Object.keys(DICTIONARIES) as Array<keyof typeof DICTIONARIES>

  it('ships more than one language', () => {
    expect(languages.length).toBeGreaterThan(1)
  })

  for (const language of languages) {
    it(`${language} has exactly the same keys as the first language`, () => {
      const reference = Object.keys(DICTIONARIES[languages[0]]).sort()
      const actual = Object.keys(DICTIONARIES[language]).sort()
      const missing = reference.filter((key) => !actual.includes(key))
      const extra = actual.filter((key) => !reference.includes(key))
      expect({ language, missing, extra }).toEqual({ language, missing: [], extra: [] })
    })
  }
})
