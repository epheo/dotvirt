// What DeskuBe would refuse of a new pool, desktop made one by one or class,
// said before anything is sent. The staging gate refuses the same of what the
// form sends (internal/changeset/desktopguard.go), naming the same manifest
// paths; the cases in internal/changeset/testdata/desktopspecs.json hold the
// two to one answer.
import type { DesktopClassCreate, DesktopCreate, DesktopPoolCreate } from '#lib/api.js';
import { DesktopPersonal, DesktopShared, MaxPoolName } from '#lib/model.gen.js';

export interface Refusal {
	// The manifest path refused, as the server names it: spec.warm.
	path: string;
	why: string;
}

// Go's time.ParseDuration, which DeskuBe's controller reads durations with:
// a sign, then numbers each with its unit, or a bare 0. No day unit.
const DURATION = /^[-+]?(0|((\d+(\.\d*)?|\.\d+)(ns|us|\u00b5s|\u03bcs|ms|s|m|h))+)$/;
export const goDuration = (s: string) => DURATION.test(s);

// A pool's name starts its desktops' names.
const POOL_NAME = /^[a-z]([-a-z0-9]*[a-z0-9])?$/;
export const POOL_NAME_HINT = `A DNS label that starts with a letter, ${MaxPoolName} characters at most: its desktops' names start with it.`;

const whole = (n: number, floor: number) => Number.isInteger(n) && n >= floor;

function durations(
	s: Partial<Record<'idleTimeout' | 'releaseAfter', string>>,
	labels: Partial<Record<'idleTimeout' | 'releaseAfter', string>>,
): Refusal[] {
	const out: Refusal[] = [];
	for (const [key, label] of Object.entries(labels) as ['idleTimeout' | 'releaseAfter', string][]) {
		const v = s[key];
		if (v && !goDuration(v))
			out.push({ path: `spec.${key}`, why: `${label} is a duration such as 30m or 720h.` });
	}
	return out;
}

export function poolRefusals(s: DesktopPoolCreate): Refusal[] {
	const out: Refusal[] = [];
	if (s.name.length > MaxPoolName || !POOL_NAME.test(s.name))
		out.push({ path: 'metadata.name', why: POOL_NAME_HINT });
	if (!s.class)
		out.push({ path: 'spec.className', why: 'Name the class its desktops are made of.' });
	const seats = whole(s.seats, 1);
	if (!seats) out.push({ path: 'spec.seats', why: 'Seats is a whole number of at least 1.' });
	const warm = s.warm ?? 0;
	if (!whole(warm, 0))
		out.push({ path: 'spec.warm', why: 'Warm is a whole number of at least 0.' });
	else if (seats && warm > s.seats)
		out.push({
			path: 'spec.warm',
			why: 'Warm cannot exceed seats: a pool keeps warm only desktops it has seats for.',
		});
	if (s.assignment && s.assignment !== DesktopPersonal && s.assignment !== DesktopShared)
		out.push({ path: 'spec.assignment', why: 'A pool is Personal or Shared.' });
	if (s.releaseAfter && s.assignment && s.assignment !== DesktopPersonal)
		out.push({
			path: 'spec.releaseAfter',
			why: 'Release after is for a Personal pool: a Shared desktop keeps no home to release.',
		});
	else out.push(...durations(s, { releaseAfter: 'Release after' }));
	(s.subjects ?? []).forEach((sub, i) => {
		if ((sub.kind !== 'User' && sub.kind !== 'Group') || !sub.name)
			out.push({
				path: 'spec.subjects',
				why: `Who may claim, row ${i + 1}: a User or a Group, by name.`,
			});
	});
	out.push(...durations(s, { idleTimeout: 'Idle timeout' }));
	return out;
}

export function desktopRefusals(s: DesktopCreate): Refusal[] {
	return s.class || s.image
		? []
		: [{ path: 'spec.className', why: 'A desktop is made of a class or an image.' }];
}

export function classRefusals(s: DesktopClassCreate): Refusal[] {
	const out: Refusal[] = [];
	if (!s.image) out.push({ path: 'spec.image', why: 'Name the image its desktops run.' });
	out.push(...durations(s, { idleTimeout: 'Idle timeout' }));
	return out;
}
