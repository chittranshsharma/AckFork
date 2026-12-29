// Shapes written by the Go engine. See lab/trace.go, review/ and history/types.go.

export interface Outcome { result: string; owner?: string; receipt?: string }
export interface Command { kind: string; resource?: string; buyer?: string; request?: string }
export interface Msg { id: string; type: string; from: number; to: number; term: number; ok?: boolean; entries?: number; prev?: number; match?: number; commit?: number }
export interface Cell { i: number; t: number; k: string; r?: string; b?: string }
export interface View { up: boolean; role: string; term: number; vote: number; leader: number; commit: number; applied: number; snap: number; durable: number; owner: string; log?: Cell[] }
export interface Event {
  seq: number; at: number; kind: string; node?: number; cause?: number; action?: string; term?: number; index?: number
  msg?: Msg; client?: string; request?: string; attempt?: string; cmd?: Command; out?: Outcome; quorum?: number[]; stored?: number[]; note?: string; view?: View
}
export interface Action {
  id: string; at: number; kind: string; node?: number; groups?: number[][]; from?: number; to?: number; duration?: number; loss?: number; dup?: number
  extra?: number; nth?: number; point?: string; client?: string; op?: string; buyer?: string; request?: string
}
export interface Expect { deadline: number; resolve: string[]; confirmed: number; finalRead?: string; converge?: boolean }
export interface Recipe {
  schema: string; name: string; note?: string; seed: number; nodes: number; resource: string; horizon: number; minDelay: number; maxDelay: number; flush: number
  apply: number; snapshotEvery?: number; retry: { timeout: number; backoff: number; maxAttempts: number }; actions: Action[]; expect: Expect; parent?: { digest: string; at: number }
}
export interface Row { type: string; id: string; ord?: number; client?: string; op?: string; resource?: string; buyer?: string; request: string; attempt: string; result?: string; owner?: string; receipt?: string }
export interface HistoryFile {
  envelope: { experiment: string; contract: { id: string; resource: string }; provenance: { kind: string; source: string }; ordering: { source: string }; window: { complete: boolean; closedWorld: boolean } }
  rows: Row[]; edges?: { before: string; after: string }[]; ended: boolean; endCount: number
}
export interface Trace {
  schema: string; engine: string; policy: string; recipe: Recipe; events: Event[]; history: HistoryFile
  violations: { invariant: string; seq: number; text: string }[]; skipped: string[]; converged: boolean; truncated?: boolean; digest: string
}

export interface Finding { rule: string; breaks: boolean; records: string[]; requests?: string[]; text: string; assumes?: string }
export interface Operation { id: string; kind: string; request: string; buyer?: string; result: string; owner?: string; receipt?: string; attempts: string[] | null; call?: number; return?: number }
export interface Audit {
  status: string; experiment?: string; resource?: string; contract: string; completion: string; evidence: string; findings: Finding[]; gaps: { records?: string[]; text: string }[]
  unresolved: string[]; attempts: { id: string; request: string; op: string; buyer?: string; invoked?: string; observed: string[]; results: string[] }[]
  operations: Operation[]; witness?: string[]; checker: { engines: string[] | null; operations: number; note?: string }; error?: string
}
export interface Reply {
  row: string; seen: number; sent: number; proposed: number; committed: number; applied: number; node: number; index: number; term: number; stored: number[]; need: number
  supported: boolean; client: string; request: string; result: string; owner: string; receipt?: string
}
export interface Build { id: string; label: string; teaching: boolean; separate: boolean; sha256?: string; go?: string; revision?: string }
export interface Side {
  build: Build; contract: Audit; progress: { status: string; checks: { name: string; ok: boolean; text: string }[]; resumed: number }
  invariants: { status: string; notes: string[] }; evidence: { status: string; notes: string[] }
  landmarks: { unsupported: number; contradiction: number; agreed: number }; replies: Reply[]; events: number; digest: string
}
export interface Review {
  recipe: Recipe; separate: boolean; decision: string; reasons: string[]; baseline?: Side; candidate?: Side; controls: { name: string; ok: boolean; text: string; winner?: string }[]
}
export interface Reduction {
  strategy: string; signature: { rule: string; requests: string[] }; original: Recipe; reduced: Recipe; events: [number, number]
  attempts: { change: string; accepted: boolean; reason: string; calls: number }[]; kept: { id: string; pinned: boolean; why: string }[]
  calls: number; oneMinimal: boolean; stop: string; error?: string
}
export interface Run { trace: Trace; side: Side; shared?: number }
export interface Pairing { review: Review; baseline: Trace; candidate: Trace; reduction?: Reduction }
export interface Case {
  schema: string; name: string; engine: string; provenance: string; full?: { baseline: Trace; candidate: Trace }; reduced?: { baseline: Trace; candidate: Trace }
  import?: HistoryFile; reduction?: Reduction; review?: Review; reducedReview?: Review; audit?: Audit; reproduce: string[]
}
export interface Info { engine: string; local: boolean; canVerify: boolean; builds: Build[]; policies: Build[]; scenarios: Recipe[]; profiles: string[]; limits: Record<string, number> }
export interface Verification { status: string; consistent: boolean; decision?: string; reduced?: string; audit?: string; replayed: number; discrepancies: string[]; notes: string[] }
export interface Exported { slug: string; files: Record<string, string>; commands: string[] }
export interface TestRun { target: string; expected: string; passed: boolean; asExpected: boolean; assertion: string }
