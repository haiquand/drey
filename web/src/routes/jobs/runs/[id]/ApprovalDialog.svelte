<script lang="ts">
	import { untrack } from 'svelte';
	import * as Alert from '$lib/components/ui/alert';
	import { Button } from '$lib/components/ui/button';
	import * as Dialog from '$lib/components/ui/dialog';
	import { Input } from '$lib/components/ui/input';
	import { Textarea } from '$lib/components/ui/textarea';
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

<Dialog.Root bind:open>
	<Dialog.Content class="sm:max-w-lg">
		<Dialog.Header>
			<Dialog.Title class="text-lg font-semibold">
				{mode === 'approve'
					? i18n.t('jobs.approval.titleApprove')
					: i18n.t('jobs.approval.titleReject')}
			</Dialog.Title>
			{#if step}
				<Dialog.Description>
					{i18n.t('jobs.approval.description', { step: step.step_id, action: step.action })}
				</Dialog.Description>
			{/if}
		</Dialog.Header>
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
					<Textarea
						id="approval-reason"
						bind:value={reason}
						rows={3}
						placeholder={i18n.t('jobs.approval.reasonPlaceholder')}
						required
					/>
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
				<Alert.Root variant="destructive">
					<Alert.Title>{i18n.t('jobs.approval.errorTitle')}</Alert.Title>
					<Alert.Description>{error}</Alert.Description>
				</Alert.Root>
			{/if}

			<Dialog.Footer>
				<Button variant="outline" onclick={() => (open = false)}>
					{i18n.t('jobs.approval.cancel')}
				</Button>
				<Button
					type="submit"
					variant={mode === 'approve' ? 'default' : 'destructive'}
					class={mode === 'reject' ? 'bg-rose-600 text-white hover:bg-rose-700' : undefined}
					disabled={busy}
				>
					{busy
						? i18n.t('jobs.approval.submitting')
						: mode === 'approve'
							? i18n.t('jobs.approval.approveStep')
							: i18n.t('jobs.approval.rejectStep')}
				</Button>
			</Dialog.Footer>
		</form>
	</Dialog.Content>
</Dialog.Root>
