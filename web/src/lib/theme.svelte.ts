const THEME_KEY = 'drey.theme';

class ThemeStore {
	dark = $state(false);

	init(): void {
		if (typeof window === 'undefined') return;
		const stored = localStorage.getItem(THEME_KEY);
		this.dark = stored ? stored === 'dark' : window.matchMedia('(prefers-color-scheme: dark)').matches;
		this.apply();
	}

	toggle(): void {
		this.dark = !this.dark;
		this.apply();
	}

	private apply(): void {
		if (typeof document === 'undefined') return;
		document.documentElement.classList.toggle('dark', this.dark);
		localStorage.setItem(THEME_KEY, this.dark ? 'dark' : 'light');
	}
}

export const theme = new ThemeStore();
