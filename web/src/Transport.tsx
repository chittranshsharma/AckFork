import { useEffect, useRef, type CSSProperties, type ReactNode } from 'react'
import { Icon } from './icons.tsx'
import { seqAt } from './trace.ts'
import type { Trace } from './types.ts'

export interface Clock { seq: number; time: number }

interface Props { trace: Trace; clock: Clock; playing: boolean; speed: number; landmarks: { unsupported: number; contradiction: number; agreed: number }; onPlay: () => void; onSpeed: (s: number) => void; onStep: (d: number) => void; onSeek: (tick: number) => void; onJump: (seq: number) => void; children?: ReactNode }

export const speeds = [0.25, 0.5, 1, 2]

export function Transport(p: Props) {
  const at = (seq: number) => p.trace.events[seq - 1]?.at ?? 0
  const [first, last] = [seqAt(p.trace, at(p.clock.seq) - 1), seqAt(p.trace, at(p.clock.seq))]
  const marks = [
    { key: '1', text: 'Unsupported Answer', seq: p.landmarks.unsupported },
    { key: '2', text: 'Contradiction', seq: p.landmarks.contradiction },
    { key: '3', text: 'Replicas Agree', seq: p.landmarks.agreed },
  ].filter((m) => m.seq)
  return (
    <div className="transport" role="group" aria-label="Playback">
      <div className="keys">
        <button className="icon-button" onClick={() => p.onJump(1)} aria-label="Go to start" title="Go to start (Home)"><Icon name="start" /></button>
        <button className="icon-button" onClick={() => p.onStep(-1)} aria-label="Previous event" title="Previous event (←)"><Icon name="back" /></button>
        <button className="icon-button big" onClick={p.onPlay} aria-label={p.playing ? 'Pause' : 'Play'} title="Play or pause (Space)"><Icon name={p.playing ? 'pause' : 'play'} size={18} /></button>
        <button className="icon-button" onClick={() => p.onStep(1)} aria-label="Next event" title="Next event (→)"><Icon name="forward" /></button>
      </div>
      <input
        type="range" className="scrub" style={{ '--p': `${(p.clock.time / p.trace.recipe.horizon) * 100}%` } as CSSProperties} min={0} max={p.trace.recipe.horizon} step={1} value={Math.round(p.clock.time)} aria-label="Time in ticks"
        aria-valuetext={`Tick ${Math.round(p.clock.time)}, event ${p.clock.seq} of ${p.trace.events.length}`}
        onChange={(e) => p.onSeek(Number(e.target.value))}
      />
      <output className="where"><b>{Math.round(p.clock.time)}</b> <span>event {p.clock.seq} of {p.trace.events.length}</span>{p.clock.seq > 0 && <small>{last - first === 1 ? 'the only one' : `number ${p.clock.seq - first} of ${last - first}`} in tick {at(p.clock.seq)}</small>}</output>
      <label className="select small"><span className="sr">Speed</span>
        <select value={p.speed} onChange={(e) => p.onSpeed(Number(e.target.value))}>{speeds.map((s) => <option key={s} value={s}>{s}×</option>)}</select>
      </label>
      <div className="jumps">
        {marks.map((m) => <button key={m.key} className="button small" aria-current={p.clock.seq === m.seq || undefined} onClick={() => p.onJump(m.seq)} title={`Jump to ${at(m.seq)} (${m.key})`}>{m.text}</button>)}
        {p.children}
      </div>
    </div>
  )
}

/** Moves the clock while playing. 1× covers 200 ticks a second. */
export function usePlayback(playing: boolean, speed: number, horizon: number, advance: (ticks: number) => void) {
  const step = useRef(advance)
  useEffect(() => { step.current = advance })
  useEffect(() => {
    if (!playing) return
    let last = performance.now()
    let frame = requestAnimationFrame(function tick(now) {
      step.current(((now - last) / 1000) * 200 * speed)
      last = now
      frame = requestAnimationFrame(tick)
    })
    return () => cancelAnimationFrame(frame)
  }, [playing, speed, horizon])
}
