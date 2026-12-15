import { describe, expect, it } from 'vitest';
import { createLatestRequestGuard } from '../src/lib/async/latest-request';

function deferred<T>() {
	let resolve!: (value: T) => void;
	let reject!: (reason?: unknown) => void;
	const promise = new Promise<T>((res, rej) => {
		resolve = res;
		reject = rej;
	});
	return { promise, resolve, reject };
}

describe('latest request guard', () => {
	it('issues monotonic tokens and aborts prior requests on next and reset', () => {
		const guard = createLatestRequestGuard();
		const first = guard.next();
		expect(first.token).toBe(1);
		expect(guard.isLatest(first.token)).toBe(true);
		expect(first.signal.aborted).toBe(false);

		const second = guard.next();
		expect(second.token).toBeGreaterThan(first.token);
		expect(first.signal.aborted).toBe(true);
		expect(second.signal.aborted).toBe(false);
		expect(guard.isLatest(first.token)).toBe(false);
		expect(guard.isLatest(second.token)).toBe(true);

		guard.reset();
		expect(second.signal.aborted).toBe(true);
		expect(guard.isLatest(second.token)).toBe(false);

		const third = guard.next();
		expect(third.token).toBeGreaterThan(second.token);
		expect(third.signal.aborted).toBe(false);
		expect(guard.isLatest(third.token)).toBe(true);
	});

	it('never lets a slow out-of-order request overwrite the newest result on resolve or reject', async () => {
		for (const staleOutcome of ['resolve', 'reject'] as const) {
			const guard = createLatestRequestGuard();
			let value = 'idle';
			let error = '';
			const apply = (ticket: { token: number }, update: () => void) => {
				if (!guard.isLatest(ticket.token)) return;
				update();
			};

			const slow = deferred<string>();
			const slowTicket = guard.next();
			const slowPromise = slow.promise.then(
				(result) => {
					apply(slowTicket, () => {
						value = result;
					});
					return result;
				},
				(reason: unknown) => {
					apply(slowTicket, () => {
						error = reason instanceof Error ? reason.message : String(reason);
					});
				}
			);

			const fastTicket = guard.next();
			expect(slowTicket.signal.aborted).toBe(true);
			apply(fastTicket, () => {
				value = 'fast';
			});
			expect(guard.isLatest(fastTicket.token)).toBe(true);
			expect(guard.isLatest(slowTicket.token)).toBe(false);

			if (staleOutcome === 'resolve') {
				slow.resolve('slow');
			} else {
				slow.reject(new Error('slow failed'));
			}
			await slowPromise;

			expect(value).toBe('fast');
			expect(error).toBe('');
		}
	});
});
