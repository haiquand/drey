<script lang="ts">
	import { untrack } from 'svelte';
	import Alert from '$lib/components/Alert.svelte';
	import Button from '$lib/components/Button.svelte';
	import Dialog from '$lib/components/Dialog.svelte';
	import Input from '$lib/components/Input.svelte';
	import { i18n } from '$lib/i18n/index.svelte';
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
		if (key === untrack(() => lastKey)) return;
		lastKey = key;
		if (!key) return;
		untrack(() => {
			actor = '';
			reason = '';
		});
	});

	async function submit(event: SubmitEvent): Promise<void> {
		event.preventDefault();
		const saved = await onSubmit(actor, reason);
		if (saved) open = false;
	}
</script>

<Dialog
	bind:open
	title={mode === 'approve'
		? i18n.t('jobs.approval.titleApprove')
		: i18n.t('jobs.approval.titleReject')}
	description={step
		? i18n.t('jobs.approval.description', { step: step.step_id, action: step.action })
		: undefined}
>
	<form class="space-y-4" onsubmit={submit}>
		<div class="space-y-2">
			<label class="text-sm font-medium" for="approval-actor">
				{mode === 'approve'
					? i18n.t('jobs.approval.approvedBy')
					: i18n.t('jobs.approval.rejectedBy')}
			</label>
			<Input
				id="approval-actor"
				bind:value={actor}
				placeholder={i18n.t('jobs.approval.actorPlaceholder')}
				autocomplete="off"
				required
			/>
		</div>

		{#if mode === 'reject'}
			<div class="space-y-2">
				<label class="text-sm font-medium" for="approval-reason">
					{i18n.t('jobs.approval.reason')}
				</label>
				<textarea
					id="approval-reason"
					bind:value={reason}
					rows="3"
					class="w-full rounded-lg border border-slate-300 bg-white px-3 py-2 text-sm text-slate-900 shadow-sm outline-none transition placeholder:text-slate-400 focus:border-indigo-500 focus:ring-2 focus:ring-indigo-500/20 dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
					placeholder={i18n.t('jobs.approval.reasonPlaceholder')}
					required
				></textarea>
			</div>
		{/if}

		{#if step?.approval_deadline}
			<p class="text-xs text-slate-500 dark:text-slate-400">
				{i18n.t('jobs.approval.deadline', {
					time: preferences.formatTimestamp(step.approval_deadline)
				})}
			</p>
		{/if}

		{#if error}
			<Alert variant="error" title={i18n.t('jobs.approval.errorTitle')}>{error}</Alert>
		{/if}

		<div class="flex justify-end gap-2">
			<Button variant="outline" onclick={() => (open = false)}>
				{i18n.t('jobs.approval.cancel')}
			</Button>
			<Button
				type="submit"
				variant={mode === 'approve' ? 'primary' : 'danger'}
				disabled={busy}
			>
				{busy
					? i18n.t('jobs.approval.submitting')
					: mode === 'approve'
						? i18n.t('jobs.approval.approveStep')
						: i18n.t('jobs.approval.rejectStep')}
			</Button>
		</div>
	</form>
</Dialog>
