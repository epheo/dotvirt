// The one status vocabulary: five tones, two shapes (StatusDot / StatusPill),
// and the domain mappers that translate VM power, VMI phase, alert severity,
// and task-dock rows onto them. Class maps are literal records - Tailwind only
// sees static strings.
import type { Power, ProjectSync, VM } from '#lib/api.js';
import { opStands } from '#lib/gitops.js';

export type Tone = 'ok' | 'warn' | 'danger' | 'info' | 'neutral';

export const TONE_DOT: Record<Tone, string> = {
	ok: 'bg-ok',
	warn: 'bg-warn',
	danger: 'bg-danger',
	info: 'bg-accent',
	neutral: 'bg-ink-faint',
};

// PF label anatomy: tinted fill, border from the dot color, dark status ink.
export const TONE_PILL: Record<Tone, string> = {
	ok: 'border border-ok/40 bg-ok-soft text-ok-ink',
	warn: 'border border-warn/50 bg-warn-soft text-warn-ink',
	danger: 'border border-danger/30 bg-danger-soft text-danger-ink',
	info: 'border border-accent/30 bg-accent-soft text-accent-ink',
	neutral: 'border border-line bg-inset-strong text-ink-muted',
};

export const TONE_TEXT: Record<Tone, string> = {
	ok: 'text-ok-ink',
	warn: 'text-warn-ink',
	danger: 'text-danger-ink',
	info: 'text-accent-ink',
	neutral: 'text-ink-soft',
};

// A paused VMI stays phase Running, so call it out (warn) rather than ok.
export function powerTone(power: Power, paused = false): Tone {
	if (paused) return 'warn';
	return power === 'On' ? 'ok' : power === 'Off' ? 'neutral' : 'warn';
}

// KubeVirt printable status -> tone. Pattern-matched rather than enumerated:
// the error family keeps growing, transitional states all read as activity.
export function phaseTone(phase?: string, paused = false): Tone {
	if (paused) return 'warn';
	if (!phase || phase === 'Stopped') return 'neutral';
	if (phase === 'Running') return 'ok';
	if (/Err|CrashLoop|Unschedulable/.test(phase)) return 'danger';
	if (phase === 'Unknown') return 'warn';
	return 'info'; // Provisioning, Starting, Stopping, Migrating, WaitingFor...
}

// The phase a VM shows: KubeVirt's Provisioning while a disk it needs to
// start is still being created, whatever phase its waiting instance reports.
// A VM git keeps off stays Stopped; only its disks say provisioning.
export function runPhase(vm: Pick<VM, 'phase' | 'provisioning' | 'power'>): string | undefined {
	return vm.provisioning && vm.power !== 'Off' ? 'Provisioning' : vm.phase;
}

// How a VM is, for the one State cell: its run state as a dot and a word, plus
// at most one exception, the worst that applies. A healthy VM carries none, so
// only rows that need a person draw color and words.
export type VMStateView = {
	tone: Tone;
	word: string;
	// detail is the cluster's own words, shown beside the label; hint only
	// rides the tooltip.
	exception?: { tone: Tone; label: string; detail?: string; hint?: string };
};

export function vmState(vm: VM): VMStateView {
	const phase = runPhase(vm);
	const tone = phaseTone(phase, vm.paused);
	const word = vm.paused ? 'Paused' : (phase ?? (vm.power === 'Off' ? 'Stopped' : '-'));
	const exception = vm.syncError
		? { tone: 'danger' as const, label: 'Apply refused', detail: vm.syncError }
		: vm.health === 'Degraded'
			? { tone: 'warn' as const, label: 'Degraded' }
			: vm.sync === 'OutOfSync'
				? { tone: 'warn' as const, label: 'Differs from git' }
				: vm.sync === 'NotTracked'
					? { tone: 'info' as const, label: 'Not in git', hint: vm.adoptBlock }
					: vm.sync === 'Pending'
						? { tone: 'info' as const, label: 'Pending sync' }
						: undefined;
	return { tone, word, exception };
}

// Sort weight of a state: the worst of the run state and the exception, so
// "issues first" floats a crash-looping VM as high as a refused apply.
export function vmStateRank(v: VMStateView): number {
	const w = (t?: Tone) => (t === 'danger' ? 3 : t === 'warn' ? 2 : t === 'info' ? 1 : 0);
	return Math.max(v.tone === 'info' ? 0 : w(v.tone), w(v.exception?.tone));
}

// Task-dock rows: anything still moving is info (hosts pulse the dot),
// success lands ok, failures danger, standing drift warn.
export function taskTone(t: { kind: string; ok?: boolean; active?: boolean }): Tone {
	switch (t.kind) {
		case 'drift':
			return 'warn';
		case 'migration':
			return t.active ? 'info' : t.ok ? 'ok' : 'danger';
		case 'sync':
			return t.active ? 'info' : 'ok';
		case 'action':
			return t.ok ? 'ok' : 'danger';
		case 'pr':
			return 'ok';
		default:
			return 'info'; // staged
	}
}

export function severityTone(severity?: string): Tone {
	return severity === 'critical' ? 'danger' : severity === 'warning' ? 'warn' : 'neutral';
}

// Staged-change kind -> tone (Changes lane pills). Compact badges (tree rows,
// StagedBadge) deliberately collapse create/edit to info: an adopted VM's row
// reads "staged", not "healthy".
export function draftKindTone(kind: string): Tone {
	return kind === 'delete' ? 'danger' : kind === 'create' ? 'ok' : 'info';
}

// Escalate the color as utilization nears capacity (pct is 0-100).
export function usageLevelColor(pct: number, base = 'var(--chart-1)'): string {
	return pct > 90 ? 'var(--color-danger)' : pct > 75 ? 'var(--color-warn)' : base;
}

// A project's ArgoCD rollup -> one tone + label, most-alarming state first. Returns
// null for a clean (Synced + Healthy) or not-yet-known project, so a dense tree shows a
// badge only when something needs attention or is in flight - green stays implicit.
// pulse marks the actively-applying state (the "pending apply" feedback a merged
// network/policy PR produces before it settles).
export function projectSyncView(
	g?: ProjectSync,
): { tone: Tone; label: string; pulse: boolean } | null {
	if (!g) return null;
	const op = g.operation;
	if (opStands(g)) return { tone: 'danger', label: 'Sync failed', pulse: false };
	if (g.health === 'Degraded' || g.health === 'Missing')
		return { tone: 'danger', label: g.health, pulse: false };
	if (op === 'Running' || g.health === 'Progressing')
		return { tone: 'info', label: 'Applying…', pulse: true };
	// Argo holding an emptied source: the removal of the last objects, which
	// the generator lets through on its next run, or git that lost what runs.
	if (g.hold === 'deleting') return { tone: 'info', label: 'Deleting…', pulse: true };
	if (g.hold === 'pending') return { tone: 'info', label: 'Applying…', pulse: true };
	if (g.hold === 'replaced') return { tone: 'warn', label: 'Not in git', pulse: false };
	if (g.hold === 'mismatch') return { tone: 'danger', label: 'Sync held', pulse: false };
	if (g.sync === 'OutOfSync') return { tone: 'warn', label: 'Out of sync', pulse: false };
	return null; // Synced + Healthy, or unknown - no badge
}
