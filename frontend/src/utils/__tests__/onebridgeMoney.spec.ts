import { describe, expect, it } from 'vitest'
import { yuan } from '../onebridgeMoney'
describe('CNY display', () => {
  it('preserves eight fractional digits above the safe JSON integer range', () => {
    expect(yuan('10000000000')).toBe('¥100.00')
    expect(yuan('9007199254740993')).toBe('¥90071992.54740993')
    expect(yuan('1')).toBe('¥0.00000001')
    expect(yuan('0')).toBe('¥0.00')
    expect(yuan(undefined)).toBe('未知')
  })
})
