// A small hand-drawn set at one weight. All are decorative: controls carry their own names.
const paths: Record<string, string> = {
  play: 'M6 4.2v11.6a.6.6 0 0 0 .92.5l9-5.8a.6.6 0 0 0 0-1l-9-5.8A.6.6 0 0 0 6 4.2Z',
  pause: 'M6.5 4v12M13.5 4v12',
  back: 'M12.5 4.5 7 10l5.5 5.5',
  forward: 'M7.5 4.5 13 10l-5.5 5.5',
  start: 'M14.5 4.5 9 10l5.5 5.5M5.5 4.5v11',
  check: 'm4.5 10.5 3.6 3.6 7.4-8.2',
  cross: 'm5.5 5.5 9 9m0-9-9 9',
  clock: 'M10 5.5V10l3 2M17 10a7 7 0 1 1-14 0 7 7 0 0 1 14 0Z',
  minus: 'M5 10h10',
  plus: 'M10 5v10M5 10h10',
  open: 'M10 13V3.5M6.5 7 10 3.5 13.5 7M4 12v3.5A1.5 1.5 0 0 0 5.5 17h9a1.5 1.5 0 0 0 1.5-1.5V12',
  save: 'M10 3.5V13m-3.5-3.5L10 13l3.5-3.5M4 14v1.5A1.5 1.5 0 0 0 5.5 17h9a1.5 1.5 0 0 0 1.5-1.5V14',
  link: 'M8.5 11.5a3 3 0 0 0 4.2 0l2.6-2.6a3 3 0 0 0-4.2-4.2l-1 1M11.5 8.5a3 3 0 0 0-4.2 0l-2.6 2.6a3 3 0 0 0 4.2 4.2l1-1',
  help: 'M7.6 7.6a2.4 2.4 0 1 1 3.4 2.3c-.7.3-1 .8-1 1.6M10 14.2v.1M17 10a7 7 0 1 1-14 0 7 7 0 0 1 14 0Z',
}

export function Icon({ name, size = 16 }: { name: string; size?: number }) {
  const solid = name === 'play'
  return (
    <svg className="icon" width={size} height={size} viewBox="0 0 20 20" aria-hidden="true" fill={solid ? 'currentColor' : 'none'} stroke={solid ? 'none' : 'currentColor'} strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round">
      <path d={paths[name]} />
    </svg>
  )
}
