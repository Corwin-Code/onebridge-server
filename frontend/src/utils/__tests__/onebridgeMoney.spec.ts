import { describe, expect, it } from 'vitest'
import { displayYuan, yuan } from '../onebridgeMoney'
describe('CNY display', () => {
  it('preserves eight fractional digits above the safe JSON integer range', () => {
    expect(yuan('10000000000')).toBe('¥100.00')
    expect(yuan('9007199254740993')).toBe('¥90071992.54740993')
    expect(yuan('1')).toBe('¥0.00000001')
    expect(yuan('0')).toBe('¥0.00')
    expect(yuan(undefined)).toBe('未知')
  })
})

describe('desktop CNY display', () => {
  it('rounds balances and preserves detail on hover', () => {
    expect(displayYuan('8652880000', 'balance')).toBe('¥86.53')
    expect(displayYuan('8652880000', 'precision')).toBe('¥86.528800')
    expect(displayYuan('9007199254740993', 'precision')).toBe('¥90071992.547410')
  })
  it('reserves extra precision for tiny charges', () => {
    expect(displayYuan('0')).toBe('¥0.00')
    expect(displayYuan('1')).toBe('< ¥0.0001')
    expect(displayYuan('420000')).toBe('¥0.0042')
    expect(displayYuan('1000000')).toBe('¥0.01')
    expect(displayYuan('418000000')).toBe('¥4.18')
  })
})
