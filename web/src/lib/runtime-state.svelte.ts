import { api } from './api/client';

export interface RuntimeStateSnapshot {
	gitops_only?: boolean;
	version?: {
		version?: string | null;
	} | null;
}

class RuntimeStateStore {
	gitopsOnly = $state(false);
	serverVersion = $state('');
	loaded = $state(false);
	loading = $state(false);

	private generation = 0;
	private inFlight: Promise<void> | null = null;

	syncFromState(state: RuntimeStateSnapshot | null | undefined): void {
		if (!state || typeof state !== 'object') return;
		if (typeof state.gitops_only === 'boolean') {
			this.gitopsOnly = state.gitops_only;
		}
		if (typeof state.version?.version === 'string') {
			this.serverVersion = state.version.version.trim();
		}
		this.loaded = true;
	}

	async load(force = false): Promise<void> {
		if (this.loaded && !force) return;
		if (this.inFlight && !force) return this.inFlight;
		const token = ++this.generation;
		this.loading = true;
		const request = (async () => {
			try {
				const result = await api.GET('/api/v1/state');
				if (token !== this.generation) return;
				if (!result.error && result.response.ok && result.data) {
					this.syncFromState(result.data);
				}
			} catch {
				// Leave `loaded` false so subsequent ensureLoaded() calls retry.
			} finally {
				if (token === this.generation) {
					this.loading = false;
					this.inFlight = null;
				}
			}
		})();
		this.inFlight = request;
		return request;
	}

	async ensureLoaded(): Promise<void> {
		return this.load(false);
	}

	reset(): void {
		this.generation += 1;
		this.inFlight = null;
		this.gitopsOnly = false;
		this.serverVersion = '';
		this.loaded = false;
		this.loading = false;
	}
}

export const runtimeState = new RuntimeStateStore();
