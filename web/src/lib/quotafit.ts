import { bytes, cores } from '#lib/format.js';
import type { DesktopSize, NamespaceQuota } from '#lib/model.gen.js';

// The count DeskuBe's desktops are held to, as a ResourceQuota names it.
const DESKTOPS = 'count/vdiinstances.vdi.desku.be';

// quotaShort is what each of quotas cannot hold of count more desktops, each
// a pod of size, all running, in its namespace: the resource, what they would take,
// and what is left. None when they fit. DeskuBe holds back a desktop past a
// quota until there is room, so this warns and never refuses.
export function quotaShort(
	quotas: NamespaceQuota[],
	size: DesktopSize | undefined,
	count: number,
): string[] {
	if (count <= 0) return [];
	const out: string[] = [];
	for (const q of quotas) {
		for (const it of q.items) {
			const each = perDesktop(it.resource, size);
			if (!each) continue;
			const need = each * count;
			const left = Math.max(0, it.hard - it.used);
			if (need > left) out.push(`${it.resource} ${fmt(it.unit, need)}, ${fmt(it.unit, left)} left`);
		}
	}
	return out;
}

// perDesktop is what one running desktop takes of resource: one pod and one
// desktop, and that pod's requests.
function perDesktop(resource: string, size?: DesktopSize): number {
	switch (resource) {
		case 'pods':
		case DESKTOPS:
			return 1;
		case 'cpu':
		case 'requests.cpu':
			return size?.cpu ?? 0;
		case 'memory':
		case 'requests.memory':
			return size?.memory ?? 0;
	}
	const extended = resource.startsWith('requests.') ? resource.slice('requests.'.length) : '';
	return (extended && size?.gpu?.[extended]) || 0;
}

function fmt(unit: string, v: number): string {
	if (unit === 'bytes') return bytes(v);
	if (unit === 'cores') return cores(v);
	return String(v);
}
