import createClient from 'openapi-fetch';
import type { paths } from './schema';
import { clearStoredToken, getStoredToken } from './token';

let unauthorizedHandler: (() => void) | undefined;

export function setUnauthorizedHandler(handler: (() => void) | undefined): void {
	unauthorizedHandler = handler;
}

export const api = createClient<paths>({
	baseUrl: import.meta.env?.VITE_API_BASE_URL ?? ''
});

api.use({
	onRequest({ request }) {
		const token = getStoredToken();
		if (token && !request.headers.has('Authorization')) {
			request.headers.set('Authorization', `Bearer ${token}`);
		}
		return request;
	},
	onResponse({ response }) {
		if (response.status === 401) {
			clearStoredToken();
			unauthorizedHandler?.();
		}
		return response;
	}
});
