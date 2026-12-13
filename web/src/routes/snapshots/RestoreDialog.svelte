<script lang="ts">
	import Alert from '$lib/components/Alert.svelte';
	import Button from '$lib/components/Button.svelte';
	import Dialog from '$lib/components/Dialog.svelte';
	import Input from '$lib/components/Input.svelte';
	import {
		actionErrorMessage,
		planRestore,
		restoreFeedback,
		startRestore,
		type Run,
		type Snapshot
	} from '$lib/snapshots/actions';
	import { shortSnapshotId } from '$lib/snapshots/paths';

	interface Props {
		open?: boolean;
		repoID: string;
		snapshot: Snapshot | null;
		onqueued?: (run: Run) => void;
	}

	let { open = $bindable(false), repoID, snapshot, onqueued }: Props = $props();

	let target = $state('');
	let includePaths = $state('');
	let error = $state<string | null>(null);
	let message = $state<string | null>(null);
	let busy = $state(false);
	let lastKey = $state('');

	// Reset the form every time the dialog is opened for a snapshot.
	$effect(() => {
		const key = open && snapshot ? snapshot.id : '';
		if (key === lastKey) return;
		lastKey = key;
		if (!key) return;
		target = '';
		includePaths = (snapshot?.paths ?? []).join('\n');
		error = null;
		message = null;
		busy = false;
	});

	async function submit(event: SubmitEvent): Promise<void> {
		event.preventDefault();
		if (!snapshot) return;
		const planning = planRestore({ snapshotId: snapshot.id, target, includePaths });
		if (!planning.ok) {
			error = planning.error;
			return;
		}
		busy = true;
		error = null;
		message = null;
		try {
			const run = await startRestore(repoID, planning.plan.payload);
			message = restoreFeedback(run);
			onqueued?.(run);
		} catch (caught) {
			error = actionErrorMessage(caught);
		} finally {
			busy = false;
		}
	}
</script>

<Dialog
	bind:open
	title="Restore snapshot"
	description={snapshot ? `Snapshot ${shortSnapshotId(snapshot)} will be restored as a tracked run.` : undefined}
>
	<form class="space-y-4" onsubmit={submit}>
		<div class="space-y-2">
			<label class="text-sm font-medium" for="restore-target">Target path</label>
			<Input
				id="restore-target"
				bind:value={target}
				placeholder="/var/restore/drey"
				autocomplete="off"
				spellcheck={false}
				required
			/>
			<p class="text-xs text-slate-500 dark:text-slate-400">
				Absolute path on the Drey host. Drey restores the whole snapshot into this directory.
			</p>
		</div>
		<div class="space-y-2">
			<label class="text-sm font-medium" for="restore-includes">
				Include paths <span class="font-normal text-slate-500 dark:text-slate-400">(optional)</span>
			</label>
			<textarea
				id="restore-includes"
				bind:value={includePaths}
				rows="3"
				spellcheck={false}
				placeholder="/home/drey/documents"
				class="w-full rounded-lg border border-slate-300 bg-white px-3 py-2 font-mono text-xs text-slate-900 shadow-sm outline-none transition placeholder:text-slate-400 focus:border-indigo-500 focus:ring-2 focus:ring-indigo-500/20 dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100 dark:placeholder:text-slate-500"
			></textarea>
			<p class="text-xs text-slate-500 dark:text-slate-400">
				One path per line or comma separated. Paths are validated and echoed in the confirmation;
				the restore API accepts the full snapshot plus the target directory.
			</p>
		</div>
		{#if error}<Alert variant="error" title="Restore not started">{error}</Alert>{/if}
		{#if message}<Alert variant="success" title="Restore queued">{message}</Alert>{/if}
		<div class="flex justify-end">
			<Button type="submit" disabled={busy || !snapshot}>
				{busy ? 'Queueing restore…' : 'Start restore'}
			</Button>
		</div>
	</form>
</Dialog>
