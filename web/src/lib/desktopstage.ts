// The one reason a new pool's or desktop's Stage waits on, in the order a
// person clears them: the guard, the place, a class, who, then the fields.
// The first that holds is the one the button says.

const GUARD_STALE = 'Reinstall the guard first';
const GUARD_MISSING = 'Install the guard first';
export const CLASS_FIRST = 'Add a class first';
export const CLASS_UNUSABLE = 'No class may be used here';
export const PICK_CLAIMERS = 'Pick who may claim one';
export const PICK_OWNER = 'Pick its owner';

// The guard as read by whoever may install it: '' where it stands, or where
// it was not read.
export function guardReason(state: string | undefined): string {
	if (state === 'Outdated') return GUARD_STALE;
	if (state === 'NotInstalled') return GUARD_MISSING;
	return '';
}

export function stageReasons(r: {
	guard?: string;
	place?: string;
	cls?: string;
	who?: string;
	fields: readonly string[];
}): string[] {
	return [r.guard, r.place, r.cls, r.who, ...r.fields].filter((s): s is string => !!s);
}
