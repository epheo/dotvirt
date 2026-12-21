import type { ProjectSync, VM } from './api';

// declaredShape is what a frame says git declares of a VM, as one string: the
// fields drift compares (manifest.DiffVMs) and the file that holds them. The
// frame reads them from git, so it moves when a merge does, with or without
// Argo, and for a caller who sees only part of the project. Run state is not
// in it.
export const declaredShape = (vm: VM): string =>
	JSON.stringify([
		vm.sourceFile,
		vm.power,
		vm.cpuCores,
		vm.memory,
		vm.instancetype,
		vm.preference,
		vm.drsExclude,
		vm.evictionStrategy,
		vm.labels,
		vm.scheduling?.pin,
		vm.scheduling?.groups,
		vm.disks?.map((d) => [d.name, d.size]),
		vm.networks?.map((n) => n.name),
	]);

// A VM git does not describe that adopting would bring under git: nothing else
// manages it (adoptBlock says what does).
export const adoptable = (vm: Pick<VM, 'sync' | 'adoptBlock'>): boolean =>
	vm.sync === 'NotTracked' && !vm.adoptBlock;

// The gitOps rollup carries two error planes in one syncError field: comparison
// errors (unreachable or lost repo - no operation ran) and apply failures (the
// merged change was refused by the cluster). Recovery flows key on the first
// only; offering "Recover repo" on an apply failure invites re-creating a
// healthy repo.
// A Failed/Error operation that still stands. Once the app converges (Synced),
// Argo never replaces the operation record - no new operation runs while live
// matches git - so the phase alone is history, not a problem. EVERY consumer of
// the operation phase must go through this gate.
export const opStands = (g?: ProjectSync | null): boolean =>
	(g?.operation === 'Failed' || g?.operation === 'Error') && g?.sync !== 'Synced';

export const opFailed = (g?: ProjectSync | null): boolean => opStands(g) && !!g?.syncError;

// The comparison-plane error, or '' when there is none (including when the
// error is an apply failure, or Argo holding an emptied source, which hold
// words). A Synced app compared fine, so its repo is reachable: a syncError
// left there is a retired apply failure.
export const repoError = (g?: ProjectSync | null): string =>
	g?.syncError && !g.hold && g.sync !== 'Synced' && !opFailed(g) ? g.syncError : '';

// Git no longer declares what the project runs: its repo was re-created or
// rewritten, and ArgoCD keeps the objects until they are adopted back.
export const lostToGit = (g?: ProjectSync | null): boolean => g?.hold === 'replaced';

// What ArgoCD holding a project's emptied source means, in one sentence.
export function holdSentence(g?: ProjectSync | null): string {
	switch (g?.hold) {
		case 'deleting':
			return "ArgoCD is removing this project's last objects, as git now declares none.";
		case 'pending':
			return "ArgoCD holds this project's emptied source while the console reads its git history.";
		case 'replaced':
			return "Git no longer declares this project's running objects: its repo was re-created or rewritten. ArgoCD keeps them until they are adopted into git.";
		case 'mismatch':
			return "ArgoCD would delete everything this project runs, though git did not remove it. An admin must check the project's Argo application.";
	}
	return '';
}
