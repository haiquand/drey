<script lang="ts">
	import { untrack } from 'svelte';
	import { page } from '$app/state';
	import { toast } from 'svelte-sonner';
	import ArrowLeftIcon from '@lucide/svelte/icons/arrow-left';
	import CopyIcon from '@lucide/svelte/icons/copy';
	import GitBranchIcon from '@lucide/svelte/icons/git-branch';
	import LockIcon from '@lucide/svelte/icons/lock';
	import * as Alert from '$lib/components/ui/alert';
	import * as Breadcrumb from '$lib/components/ui/breadcrumb';
	import { Button } from '$lib/components/ui/button';
	import { Skeleton } from '$lib/components/ui/skeleton';
	import { copyTextToClipboard } from '$lib/components/clipboard';
	import { i18n } from '$lib/i18n/index.svelte';
	import { createJobsApi } from '$lib/jobs/client';
	import { describeError, fetchJobYaml, type Job } from '$lib/jobs/flow';
	import { createSyncsApi } from '$lib/syncs/client';
	import { gitManagedTitle, gitSyncOwnerName, isGitManaged } from '$lib/syncs/flow';
	import JobYamlBlock from '$lib/components/jobs/JobYamlBlock.svelte';

	const api = createJobsApi();
	const syncsApi = createSyncsApi();
	const jobId = $derived(page.params.id ?? '');

	let loading = $state(true);
	let notFound = $state(false);
	let error = $state<string | null>(null);
	let job = $state<Job | null>(null);
	let yaml = $state('');
	let syncId = $state('');
	let syncName = $state('');
	let loadedId = '';
	let requestSeq = 0;

	$effect(() => {
		const id = jobId;
		if (!id || id === untrack(() => loadedId)) return;
		loadedId = id;
		untrack(() => {
			void load(id);
		});
	});

	async function load(id: string): Promise<void> {
		const seq = ++requestSeq;
		loading = true;
		notFound = false;
		error = null;
		job = null;
		yaml = '';
		syncId = '';
		syncName = '';
		try {
			const [jobData, yamlData, syncList] = await Promise.all([
				api.getJob(id),
				fetchJobYaml(api, id),
				syncsApi.listSyncs().catch(() => [])
			]);
			if (seq !== requestSeq || id !== jobId) return;
			job = jobData;
			yaml = yamlData;
			if (isGitManaged(jobData.managed_by)) {
				const owner = gitSyncOwnerName(jobData.managed_by);
				syncName = owner;
				syncId = syncList.find((candidate) => candidate.name === owner)?.id ?? '';
			}
		} catch (caught) {
			if (seq !== requestSeq || id !== jobId) return;
			const message = describeError(caught);
			if (/not found|404/i.test(message)) notFound = true;
			else error = message;
		} finally {
			if (seq === requestSeq) loading = false;
		}
	}

	async function copyYaml(): Promise<void> {
		if (!yaml) return;
		const ok = await copyTextToClipboard(yaml);
		if (ok) toast.success(i18n.t('jobs.yaml.copied'));
		else toast.error(i18n.t('jobs.yaml.copyFailed'));
	}
</script>

{#if loading}
	<div class="space-y-4">
		<Skeleton class="h-4 w-56 rounded-full" />
		<Skeleton class="h-8 w-72 rounded-full" />
		<Skeleton class="h-96 w-full rounded-2xl" />
	</div>
{:else if notFound}
	<div class="space-y-4">
		<Alert.Root class="rounded-2xl border-rose-200 bg-rose-50 text-rose-900 dark:border-rose-900/60 dark:bg-rose-950/40 dark:text-rose-200">
			<Alert.Title>{i18n.t('jobs.detail.notFoundTitle')}</Alert.Title>
			<Alert.Description class="text-inherit">{i18n.t('jobs.detail.notFoundDescription')}</Alert.Description>
		</Alert.Root>
		<Button href="/jobs" variant="outline" class="rounded-full">
			<ArrowLeftIcon class="size-4" aria-hidden="true" />
			{i18n.t('jobs.detail.back')}
		</Button>
	</div>
{:else if error || !job}
	<div class="space-y-4">
		<Alert.Root class="rounded-2xl border-rose-200 bg-rose-50 text-rose-900 dark:border-rose-900/60 dark:bg-rose-950/40 dark:text-rose-200">
			<Alert.Title>{i18n.t('jobs.yaml.loadErrorTitle')}</Alert.Title>
			<Alert.Description class="text-inherit">{error ?? i18n.t('jobs.yaml.loadErrorTitle')}</Alert.Description>
		</Alert.Root>
		<Button href="/jobs" variant="outline" class="rounded-full">
			<ArrowLeftIcon class="size-4" aria-hidden="true" />
			{i18n.t('jobs.detail.back')}
		</Button>
	</div>
{:else}
	<div class="space-y-4">
		<Breadcrumb.Root>
			<Breadcrumb.List>
				<Breadcrumb.Item>
					<Breadcrumb.Link href="/jobs" class="text-xs">{i18n.t('jobs.detail.breadcrumb')}</Breadcrumb.Link>
				</Breadcrumb.Item>
				<Breadcrumb.Separator />
				<Breadcrumb.Item>
					<Breadcrumb.Link href={`/jobs/${encodeURIComponent(job.id)}`} class="max-w-[240px] truncate text-xs">
						{job.name}
					</Breadcrumb.Link>
				</Breadcrumb.Item>
				<Breadcrumb.Separator />
				<Breadcrumb.Item>
					<Breadcrumb.Page class="text-xs font-medium text-foreground">
						{i18n.t('jobs.yaml.breadcrumb')}
					</Breadcrumb.Page>
				</Breadcrumb.Item>
			</Breadcrumb.List>
		</Breadcrumb.Root>

		<div class="flex flex-wrap items-center justify-between gap-3">
			<div class="flex min-w-0 flex-wrap items-center gap-2.5">
				<h1 class="truncate text-[22px] font-semibold leading-none tracking-tight">{job.name}</h1>
				<span class="inline-flex items-center gap-1 rounded-full border border-border bg-card px-2.5 py-0.5 text-[10px] font-semibold tracking-wide text-muted-foreground">
					<LockIcon class="size-3" aria-hidden="true" />
					{i18n.t('jobs.badge.yaml')}
				</span>
				{#if isGitManaged(job.managed_by)}
					<a
						href={syncId ? `/gitops/${encodeURIComponent(syncId)}` : '/gitops'}
						class="inline-flex items-center gap-1.5 rounded-full border border-border bg-card px-2.5 py-1 font-mono text-[11px] text-muted-foreground transition-colors hover:text-foreground"
						title={gitManagedTitle(job.managed_by)}
					>
						<GitBranchIcon class="size-3" aria-hidden="true" />
						{syncName || gitSyncOwnerName(job.managed_by)}
					</a>
				{/if}
			</div>
			<Button variant="outline" class="rounded-full bg-card" onclick={() => void copyYaml()} disabled={!yaml}>
				<CopyIcon class="size-4" aria-hidden="true" />
				{i18n.t('jobs.yaml.copyYaml')}
			</Button>
		</div>

		{#if !yaml}
			<div class="rounded-2xl border border-border bg-card p-10 text-center text-sm text-muted-foreground">
				{i18n.t('jobs.yaml.empty')}
			</div>
		{:else}
			<JobYamlBlock yaml={yaml} title={`${job.name}.yaml`} />
		{/if}
	</div>
{/if}
