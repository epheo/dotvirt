import { api, readRetryDelay, transient, Unauthorized, type AdminObjects } from '#lib/api.js';

// What the install asks a cluster admin to install, read once for whoever
// may install it all: the banner lists it, and a new pool's or desktop's form
// reads from it whether the desktops guard stands. Never polled: an install
// reads it again. A read that failed transiently is tried again later.
class AdminObjectsStore {
	value = $state.raw<AdminObjects | null>(null);
	#asked = false;
	#gen = 0;
	#failures = 0;
	#retry: ReturnType<typeof setTimeout> | undefined;

	load() {
		if (this.#asked) return;
		this.#asked = true;
		void this.#read();
	}

	async #read() {
		clearTimeout(this.#retry);
		const gen = ++this.#gen;
		try {
			const v = await api.adminObjects();
			if (gen !== this.#gen) return;
			this.value = v;
			this.#failures = 0;
		} catch (e) {
			if (gen !== this.#gen || e instanceof Unauthorized) return;
			this.#failures++;
			if (transient(e))
				this.#retry = setTimeout(() => void this.#read(), readRetryDelay(this.#failures));
		}
	}

	async install() {
		await api.installAdminObjects();
		await this.#read();
	}

	reset() {
		clearTimeout(this.#retry);
		this.#gen++;
		this.#asked = false;
		this.#failures = 0;
		this.value = null;
	}
}

export const adminObjects = new AdminObjectsStore();
