import { describe, expect, it } from 'vitest';
import { CLASS_FIRST, guardReason, PICK_CLAIMERS, stageReasons } from './desktopstage';

describe('stageReasons', () => {
	const all = {
		guard: 'Reinstall the guard first',
		place: 'Pick a namespace where desktops are on',
		cls: CLASS_FIRST,
		who: PICK_CLAIMERS,
		fields: ['Name the pool', 'Seats is a whole number of at least 1.'],
	};

	it('says the guard, the place, a class, who, then the fields', () => {
		expect(stageReasons(all)).toEqual([
			'Reinstall the guard first',
			'Pick a namespace where desktops are on',
			'Add a class first',
			'Pick who may claim one',
			'Name the pool',
			'Seats is a whole number of at least 1.',
		]);
	});

	it('skips what holds nothing back', () => {
		expect(stageReasons({ ...all, guard: '', place: '' })[0]).toBe(CLASS_FIRST);
		expect(stageReasons({ ...all, guard: '', place: '', cls: '' })[0]).toBe(PICK_CLAIMERS);
		expect(stageReasons({ fields: [] })).toEqual([]);
	});
});

describe('guardReason', () => {
	it('asks a reinstall of an outdated guard, an install of a missing one', () => {
		expect(guardReason('Outdated')).toBe('Reinstall the guard first');
		expect(guardReason('NotInstalled')).toBe('Install the guard first');
		expect(guardReason('Installed')).toBe('');
		expect(guardReason(undefined)).toBe('');
	});
});
