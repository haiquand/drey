export type ThemeMode = 'light' | 'dark' | 'system';

const THEME_KEY = 'drey.theme';

function prefersDark(): boolean {
	try {
		if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') return false;
		return window.matchMedia('(prefers-color-scheme: dark)').matches;
	} catch {
		// Privacy/security-restricted browsers can throw from matchMedia.
		return false;
	}
}

function readStoredTheme(): string | null {
	try {
		if (typeof localStorage === 'undefined') return null;
		return localStorage.getItem(THEME_KEY);
	} catch {
		// Storage access can throw (blocked cookies, third-party iframes, ...).
		return null;
	}
}

function persistTheme(dark: boolean): void {
	try {
		if (typeof localStorage === 'undefined') return;
		localStorage.setItem(THEME_KEY, dark ? 'dark' : 'light');
	} catch {
		// Persisting the preference is best-effort; never break boot for it.
	}
}

function applyClass(dark: boolean): void {
	try {
		if (typeof document === 'undefined') return;
		document.documentElement.classList.toggle('dark', dark);
	} catch {
		// A blocked `document.documentElement` must not break boot either.
	}
}

class ThemeStore {
	dark = $state(false);
	mode = $state<ThemeMode>('system');

	init(): void {
		if (typeof window === 'undefined') return;
		const stored = readStoredTheme();
		if (stored === 'dark' || stored === 'light') {
			this.mode = stored;
			this.dark = stored === 'dark';
		} else {
			this.mode = 'system';
			this.dark = prefersDark();
		}
		this.apply();
	}

	setMode(mode: ThemeMode, options: { persist?: boolean } = {}): void {
		if (mode !== 'light' && mode !== 'dark' && mode !== 'system') mode = 'system';
		this.mode = mode;
		this.dark = mode === 'dark' ? true : mode === 'light' ? false : prefersDark();
		this.apply(options.persist !== false);
	}

	clearStoredTheme(): void {
		try {
			if (typeof localStorage === 'undefined') return;
			localStorage.removeItem(THEME_KEY);
		} catch {
			// Storage access can throw in restricted browsers; clearing is best-effort.
		}
	}

	toggle(): void {
		this.dark = !this.dark;
		this.mode = this.dark ? 'dark' : 'light';
		this.apply(true);
	}

	private apply(persist = true): void {
		applyClass(this.dark);
		if (persist) persistTheme(this.dark);
	}
}

export const theme = new ThemeStore();
