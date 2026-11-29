import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import type { DesktopClassCreate, DesktopCreate, DesktopPoolCreate } from '#lib/api.js';
import { classRefusals, desktopRefusals, goDuration, poolRefusals } from './desktopspec';

// The forms refuse what the staging gate refuses, by the same path, and read
// durations as Go does: the cases are the ones the Go guard test reads
// (TestDesktopFormCasesAsTheGuardWeighsThem).
type Case<T> = { case: string; spec: T; refuses?: string };
const cases = JSON.parse(
	readFileSync(
		new URL('../../../internal/changeset/testdata/desktopspecs.json', import.meta.url),
		'utf8',
	),
) as {
	durations: { read: string[]; refused: string[] };
	pool: Case<DesktopPoolCreate>[];
	desktop: Case<DesktopCreate>[];
	class: Case<DesktopClassCreate>[];
};

const paths = (rs: { path: string }[]) => rs.map((r) => r.path);

describe('desktop forms', () => {
	it('answer every shared case as the guard does', () => {
		const forms = [
			[cases.pool, poolRefusals],
			[cases.desktop, desktopRefusals],
			[cases.class, classRefusals],
		] as const;
		for (const [list, refusals] of forms) {
			expect(list.length).toBeGreaterThan(2);
			for (const c of list)
				expect(paths((refusals as (s: unknown) => { path: string }[])(c.spec)), c.case).toEqual(
					c.refuses ? [c.refuses] : [],
				);
		}
	});

	it('read durations as Go does', () => {
		expect(cases.durations.read.length).toBeGreaterThan(5);
		for (const d of cases.durations.read) expect(goDuration(d), d).toBe(true);
		for (const d of cases.durations.refused) expect(goDuration(d), d).toBe(false);
	});

	it('say why with each refusal, a fraction of a seat included', () => {
		const [warm] = poolRefusals({
			namespace: 'team-a',
			name: 'lab',
			class: 'office',
			seats: 2,
			warm: 3,
		});
		expect(warm.why).toMatch(/Warm cannot exceed seats/);
		const [half] = poolRefusals({ namespace: 'team-a', name: 'lab', class: 'office', seats: 1.5 });
		expect(half.path).toBe('spec.seats');
	});
});
