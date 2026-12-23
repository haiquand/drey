<script lang="ts">
	// svelte-guard-ignore: $effect only resets local form state when the dialog open/step changes; it never re-reads the state it writes.
	import Alert from '$lib/components/Alert.svelte';
	import Button from '$lib/components/Button.svelte';
	import Dialog from '$lib/components/Dialog.svelte';
	import Input from '$lib/components/Input.svelte';
	import type { JobStepRun } from '$lib/jobs/flow';
	import { preferences } from '$lib/preferences.svelte';

	interface Props {
		open?: boolean;
		mode: 'approve' | 'reject';
		step: JobStepRun | null;
		busy?: boolean;
		error?: string | null;
		onSubmit: (actor: string, reason: string) => Promise<boolean>;
	}

	let { open = $bindable(false), mode, step, busy = false, error = null, onSubmit }: Props = $props();

	let actor = $state('');
	let reason = $state('');
	let lastKey = $state('');

	$effect(() => {
		const key = open && step ? `${mode}:${step.id}` : '';
		if (key === lastKey) return;
		lastKey = key;
		if (!key) return;
		actor = '';
		reason = '';
	});

	async function submit(event: SubmitEvent): Promise<void> {
		event.preventDefault();
		const saved = await onSubmit(actor, reason);
		if (saved) open = false;
	}
</script>

<Dialog
	bind:open
	title={mode === 'approve' ? 'Approve job step' : 'Reject job step'}
	description={step ? `Step ${step.step_id} (${step.action})` : undefined}
>
	<form class="space-y-4" onsubmit={submit}>
		<div class="space-y-2">
			<label class="text-sm font-medium" for="approval-actor">
				{mode === 'approve' ? 'Approved by' : 'Rejected by'}
			</label>
			<Input
				id="approval-actor"
				bind:value={actor}
				placeholder="your name or operator id"
				autocomplete="off"
				required
			/>
		</div>

		{#if mode === 'reject'}
			<div class="space-y-2">
				<label class="text-sm font-medium" for="approval-reason">Reason</label>
				<textarea
					id="approval-reason"
					bind:value={reason}
					rows="3"
					class="w-full rounded-lg border border-slate-300 bg-white px-3 py-2 text-sm text-slate-900 shadow-sm outline-none transition placeholder:text-slate-400 focus:border-indigo-500 focus:ring-2 focus:ring-indigo-500/20 dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
					placeholder="Why is this step rejected?"
					required
				></textarea>
			</div>
		{/if}

		{#if step?.approval_deadline}
			<p class="text-xs text-slate-500 dark:text-slate-400">
				Approval deadline: {preferences.formatTimestamp(step.approval_deadline)}
			</p>
		{/if}

		{#if error}<Alert variant="error" title="Decision not recorded">{error}</Alert>{/if}

		<div class="flex justify-end gap-2">
			<Button variant="outline" onclick={() => (open = false)}>Cancel</Button>
			<Button
				type="submit"
				variant={mode === 'approve' ? 'primary' : 'danger'}
				disabled={busy}
			>
				{busy ? 'Submitting…' : mode === 'approve' ? 'Approve step' : 'Reject step'}
			</Button>
		</div>
	</form>
</Dialog>
