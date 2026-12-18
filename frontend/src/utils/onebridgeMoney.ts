/** OneBridge transmits integer strings so large balances survive JSON parsing. */
export function yuan(units?: string | null): string {
  if (units === undefined || units === null || !/^-?\d+$/.test(units)) return '未知'
  const value = BigInt(units)
  const n = value < 0n ? -value : value
  const digits = (n % 100000000n).toString().padStart(8, '0').replace(/0+$/, '').padEnd(2, '0')
  return (value < 0n ? '−¥' : '¥') + (n / 100000000n).toString() + '.' + digits
}

/** Round integer service units before rendering, including values above 2^53. */
export function displayYuan(units?: string | null, style: 'balance' | 'precision' | 'micro' = 'micro'): string {
  if (units == null || !/^-?\d+$/.test(units)) return '—'
  const value = BigInt(units)
  const magnitude = value < 0n ? -value : value
  const digits = style === 'precision' ? 6 : style === 'micro' && magnitude < 1000000n ? 4 : 2
  const step = 10n ** BigInt(8 - digits)
  const rounded = (magnitude + step / 2n) / step
  if (style === 'micro' && magnitude > 0n && !rounded) return '< ¥0.0001'
  const str = rounded.toString().padStart(digits + 1, '0')
  const fraction = str.slice(-digits)
  return (value < 0n ? '−¥' : '¥') + str.slice(0, -digits) + '.' +
    (style === 'precision' ? fraction : fraction.replace(/0+$/, '').padEnd(2, '0'))
}
