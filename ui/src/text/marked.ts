export interface Part {
  text: string
  bold: boolean
}

// marked splits text at the names in it, the longest first, so a copy named
// after its two ends isn't split by a job named like one of them.
export function marked(text: string, names: string[]): Part[] {
  const known = names.filter(Boolean).sort((a, b) => b.length - a.length)
  if (!known.length) return [{ text, bold: false }]
  const any = known.map((n) => n.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')).join('|')
  return text
    .split(new RegExp(`(?<![\\p{L}\\p{N}])(${any})(?![\\p{L}\\p{N}])`, 'u'))
    .map((t, i) => ({ text: t, bold: i % 2 === 1 }))
    .filter((p) => p.text)
}
