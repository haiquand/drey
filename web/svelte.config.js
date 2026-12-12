import adapter from '@sveltejs/adapter-static';
import { vitePreprocess } from '@sveltejs/vite-plugin-svelte';

/** @type {import('@sveltejs/kit').Config} */
const config = {
	preprocess: vitePreprocess(),
	kit: {
		adapter: adapter({
			pages: '../internal/assets/dist',
			assets: '../internal/assets/dist',
			fallback: 'index.html',
			precompress: false,
			strict: true
		})
	}
};

export default config;
