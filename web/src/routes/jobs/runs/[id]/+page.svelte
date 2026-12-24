<script lang="ts">
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import ArrowLeftIcon from '@lucide/svelte/icons/arrow-left';
	import * as Alert from '$lib/components/ui/alert';
	import { Button } from '$lib/components/ui/button';
	import { i18n } from '$lib/i18n/index.svelte';
	import { createJobsApi } from '$lib/jobs/client';
	import { describeError } from '$lib/jobs/flow';

	const api = createJobsApi();
	const runId = $derived(page.params.id ?? '');

	let loading = $state(true);
	let error = $state<string | null>(null);

	onMount(() => {
		void resolve();
	});

	async function resolve(): Promise<void> {
		const id = runId;
		if (!id) {
			loading = false;
			return;
		}
		loading = true;
		error = null;
		try {
			const run = await api.getRun(id);
			const jobId = (run.job_id ?? '').trim();
			if (!jobId) {
				error = i18n.t('jobs.detail.notFoundDescription');
				loading = false;
				return;
			}
			await goto(`/jobs/${encodeURIComponent(jobId)}?run=${encodeURIComponent(run.id)}`, {
				replaceState: true
			});
		} catch (caught) {
			error = describeError(caught);
			loading = false;
		}
	}
</script>

{#if loading}
	<div class="rounded-2xl border border-border bg-card p-10 text-center text-sm text-muted-foreground">
		{i18n.t('common.loading')}
	</div>
{:else}
	<div class="space-y-4">
		<Alert.Root class="rounded-2xl border-rose-200 bg-rose-50 text-rose-900 dark:border-rose-900/60 dark:bg-rose-950/40 dark:text-rose-200">
			<Alert.Title>{i18n.t('jobs.detail.notFoundTitle')}</Alert.Title>
			<Alert.Description class="text-inherit">{error ?? i18n.t('jobs.detail.notFoundDescription')}</Alert.Description>
		</Alert.Root>
		<Button href="/activity" variant="outline" class="rounded-full">
			<ArrowLeftIcon class="size-4" aria-hidden="true" />
			{i18n.t('activity.title')}
		</Button>
	</div>
{/if}
