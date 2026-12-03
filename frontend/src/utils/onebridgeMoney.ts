/** OneBridge transmits integer strings so large balances survive JSON parsing. */
export function yuan(units?: string | null): string {
  if (units === undefined || units === null || !/^-?\d+$/.test(units)) return '未知'
  const value = BigInt(units)
  const n = value < 0n ? -value : value
  const digits = (n % 100000000n).toString().padStart(8, '0').replace(/0+$/, '').padEnd(2, '0')
  return (value < 0n ? '−¥' : '¥') + (n / 100000000n).toString() + '.' + digits
}
