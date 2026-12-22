/// <reference types="svelte" />
/// <reference types="vite/client" />

declare global {
	namespace App {}
}

declare module 'cronstrue/i18n' {
	import type cronstrue from 'cronstrue';
	export default cronstrue;
	export const toString: typeof cronstrue.toString;
}

declare module 'cronstrue/locales/*' {
	const locale: unknown;
	export default locale;
}

export {};
