import createClient from 'openapi-fetch';
import type { paths } from './schema';
import { clearStoredToken, getStoredToken } from './token';

let unauthorizedHandler: (() => void) | undefined;

export function setUnauthorizedHandler(handler: (() => void) | undefined): void {
	unauthorizedHandler = handler;
}

export const api = createClient<paths>({
	baseUrl: import.meta.env?.VITE_API_BASE_URL ?? '',
	credentials: 'include',
	// Resolve fetch lazily so test doubles and polyfills installed after module
	// evaluation still take effect.
	fetch: (request) => globalThis.fetch(request)
});

api.use({
	onRequest({ request }) {
		const token = getStoredToken();
		if (token && !request.headers.has('Authorization')) {
			request.headers.set('Authorization', `Bearer ${token}`);
		}
		return request;
	},
	onResponse({ request, response }) {
		if (response.status === 401) {
			const url = response.url || request.url;
			// A 401 from the login endpoint is an expected bad-credentials
			// response, not an expired session.
			if (!/\/api\/v1\/auth\/login(?:$|[?#])/.test(url)) {
				clearStoredToken();
				unauthorizedHandler?.();
			}
		}
		return response;
	}
});
