import { vmKey, type Commit, type Proposal } from './api';
import { changesHref } from './nav';

// The Changes section's selection as URL state, so a review is shareable and
// other views deep-link into it: ?project= names the lane, with &commit= (a
// full hash), &pr= or &item= selecting what the pane reviews. The section's
// scope (all, a project, a namespace) is the path, see changesHref.

export type ReviewSel =
	| { kind: 'item'; project: string; key: string }
	| { kind: 'proposal'; project: string; prNumber: number }
	| { kind: 'commit'; project: string; hash: string };

export type ReviewTarget = ReviewSel | { kind: 'history'; project: string };

const fullHash = /^[0-9a-f]{40}$/;

// A staged item's identity within its project's draft (the &item= value).
export const itemKey = (it: { resource?: string; namespace: string; name: string }) =>
	`${it.resource || 'vm'}:${vmKey(it)}`;
// A past commit's and an open PR's identities, for the lanes and the review cache.
export const commitKey = (project: string, hash: string) => `${project}@${hash}`;
export const prKey = (project: string, prNumber: number) => `${project}#${prNumber}`;

export function reviewURL(t: ReviewTarget | null): string {
	if (!t) return '/changes';
	if (t.kind === 'history') return changesHref(t.project);
	const q = new URLSearchParams({ project: t.project });
	if (t.kind === 'commit') q.set('commit', t.hash);
	else if (t.kind === 'proposal') q.set('pr', String(t.prNumber));
	else if (t.kind === 'item') q.set('item', t.key);
	return `/changes?${q}`;
}

export function parseReview(q: Pick<URLSearchParams, 'get'>): ReviewSel | null {
	const project = q.get('project');
	if (!project) return null;
	const commit = q.get('commit');
	if (commit && fullHash.test(commit)) return { kind: 'commit', project, hash: commit };
	const pr = Number(q.get('pr'));
	if (Number.isInteger(pr) && pr > 0) return { kind: 'proposal', project, prNumber: pr };
	const item = q.get('item');
	if (item) return { kind: 'item', project, key: item };
	return null;
}

export function sameReview(a: ReviewSel | null, b: ReviewSel | null): boolean {
	return reviewURL(a) === reviewURL(b);
}

// A history row's line: the merged PR's title, or who made a change whose
// title the server withheld.
export const commitTitle = (c: Commit) => (c.withheld ? `Change by ${c.author}` : c.title);
export const COMMIT_WITHHELD =
	'Its title speaks for the whole merge, so only readers of the whole repo see it.';

// Whether the app reviews p: a PR with a branch in the repo (never a fork's),
// the caller's own or in a repo they read. Any other opens in the forge.
export const reviewableHere = (p: Proposal, repoRead: (project: string) => { ok: boolean }) =>
	!!p.branch && (p.mine || repoRead(p.project).ok);

// Review-state summary for a PR: approvals against the branch rule when it
// is known; zero values are unknown planes and render nothing.
export function approvalLine(p: Proposal): { tone: 'ok' | 'warn'; text: string } | null {
	const req = p.requiredApprovals ?? 0;
	const got = p.approvals ?? 0;
	if (req > 0) {
		return got >= req
			? { tone: 'ok', text: `${got}/${req} approvals` }
			: { tone: 'warn', text: `Awaiting ${req - got} approval${req - got > 1 ? 's' : ''}` };
	}
	return got > 0 ? { tone: 'ok', text: `${got} approval${got > 1 ? 's' : ''}` } : null;
}

export function checksPill(p: Proposal): { tone: 'ok' | 'warn' | 'danger'; text: string } | null {
	switch (p.checks) {
		case 'success':
			return { tone: 'ok', text: 'Checks passed' };
		case 'pending':
			return { tone: 'warn', text: 'Checks running' };
		case 'failure':
		case 'error':
			return { tone: 'danger', text: 'Checks failed' };
	}
	return null;
}
