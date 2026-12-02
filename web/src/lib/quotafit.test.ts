import { describe, expect, it } from 'vitest';
import type { NamespaceQuota } from '#lib/model.gen.js';
import { quotaShort } from './quotafit';

const quota = (items: [string, number, number, string][]): NamespaceQuota => ({
	namespace: 'team-a-dev',
	name: 'compute',
	items: items.map(([resource, used, hard, unit]) => ({ resource, used, hard, unit })),
});

describe('quotaShort', () => {
	const size = { cpu: 2, memory: 4 * 1024 ** 3, gpu: { 'nvidia.com/gpu': 1 } };
	const q = quota([
		['requests.cpu', 4, 8, 'cores'],
		['requests.memory', 0, 16 * 1024 ** 3, 'bytes'],
		['requests.nvidia.com/gpu', 1, 2, 'count'],
		['count/vdiinstances.vdi.desku.be', 3, 10, 'count'],
		['requests.storage', 0, 1, 'bytes'],
	]);

	it('says nothing when they fit', () => {
		expect(quotaShort([q], size, 1)).toEqual([]);
	});

	it('names each resource short, with what they take and what is left', () => {
		expect(quotaShort([q], size, 3)).toEqual([
			'requests.cpu 6.00, 4.00 left',
			'requests.nvidia.com/gpu 3, 1 left',
		]);
	});

	it('counts desktops without a size, and nothing for no more desktops', () => {
		expect(quotaShort([q], undefined, 8)).toEqual(['count/vdiinstances.vdi.desku.be 8, 7 left']);
		expect(quotaShort([q], size, 0)).toEqual([]);
	});
});
