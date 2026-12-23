<script lang="ts">
	import { onMount } from 'svelte';
	import Alert from '$lib/components/Alert.svelte';
	import Badge from '$lib/components/Badge.svelte';
	import Button from '$lib/components/Button.svelte';
	import Card from '$lib/components/Card.svelte';
	import { createOverviewApi } from '$lib/overview/client';
	import {
		createOverviewState,
		loadOverview,
		type OverviewState
	} from '$lib/overview/flow';

	const api = createOverviewApi();
	const overview = $state<OverviewState>(createOverviewState());
	const cards = $derived([
		{ label: 'Repositories', value: overview.stats.counts.repositories, href: '/repositories', highlight: false },
		{ label: 'Backups', value: overview.stats.counts.backups, href: '/backups', highlight: false },
		{ label: 'Runs', value: overview.stats.counts.runs, href: '/runs', highlight: false },
		{ label: 'Snapshots', value: overview.stats.counts.snapshots, href: '/snapshots', highlight: false },
		{ label: 'Online Agents', value: overview.stats.onlineAgents, href: '/agents', highlight: false },
		{
			label: 'Pending Syncs',
			value: overview.stats.pendingSyncCount,
			href: '/gitops',
			highlight: overview.stats.pendingSyncCount > 0
		}
	]);

	const issueTimeFormatter = new Intl.DateTimeFormat(undefined, {
		dateStyle: 'medium',
		timeStyle: 'short'
	});

	onMount(() => {
		void loadOverview(overview, api);
	});

	function formatIssueTime(value: string): string {
		const date = new Date(value);
		return Number.isNaN(date.getTime()) ? value : issueTimeFormatter.format(date);
	}

	function extraIssueMessage(issue: { message: string; warnings: string[] }): string {
		let remainder = issue.message;
		for (const warning of issue.warnings) {
			remainder = remainder.split(warning).join('');
		}
		return remainder.replace(/^[\s;·-]+|[\s;·-]+$/g, '');
	}
</script>

<div class="space-y-6">
	<div class="flex flex-wrap items-start justify-between gap-4">
		<div>
			<h1 class="text-2xl font-semibold tracking-tight">Overview</h1>
			<p class="mt-2 text-sm text-slate-500 dark:text-slate-400">
				Live control-plane inventory, pending approvals, and warning or error signals.
			</p>
		</div>
		<Button variant="outline" onclick={() => loadOverview(overview, api)} disabled={overview.loading}>
			{overview.loading ? 'Refreshing…' : 'Refresh'}
		</Button>
	</div>

	{#if overview.error}
		<Alert variant="error" title="Overview unavailable">{overview.error}</Alert>
	{/if}

	<div class="grid gap-4 sm:grid-cols-2 xl:grid-cols-4">
		{#each cards as card (card.label)}
			<a href={card.href} class="block">
				<Card class="p-5 transition hover:border-indigo-300 dark:hover:border-indigo-500/40">
					<p class="text-sm text-slate-500 dark:text-slate-400">{card.label}</p>
					<p class="mt-2 text-3xl font-semibold">
						{card.value === null ? '—' : card.value}
					</p>
					{#if card.highlight}
						<Badge variant="warning" class="mt-4">Needs review</Badge>
					{:else}
						<Badge variant="muted" class="mt-4">{overview.loading ? 'Loading' : 'Live'}</Badge>
					{/if}
				</Card>
			</a>
		{/each}
	</div>

	<div class="grid gap-6 lg:grid-cols-2">
		<Card class="p-6">
			<div class="flex items-center justify-between gap-3">
				<h2 class="text-lg font-semibold">Pending approvals</h2>
				<Badge variant={overview.stats.pendingApprovals.length > 0 ? 'warning' : 'success'}>
					{overview.stats.pendingApprovals.length}
				</Badge>
			</div>
			{#if overview.stats.pendingApprovals.length === 0}
				<p class="mt-3 text-sm text-slate-500 dark:text-slate-400">No job run is waiting for approval.</p>
			{:else}
				<ul class="mt-3 space-y-2">
					{#each overview.stats.pendingApprovals as run (run.id)}
						<li>
							<a
								class="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-amber-200 p-3 text-sm hover:bg-amber-50 dark:border-amber-500/30 dark:hover:bg-amber-500/10"
								href={`/jobs/runs/${encodeURIComponent(run.id)}`}
							>
								<span class="font-mono text-xs">{run.id}</span>
								<span class="text-xs text-slate-500 dark:text-slate-400">Open run →</span>
							</a>
						</li>
					{/each}
				</ul>
			{/if}
		</Card>

		<Card class="p-6">
			<div class="flex items-center justify-between gap-3">
				<h2 class="text-lg font-semibold">Warnings & errors</h2>
				<Badge
					variant={overview.stats.issues.some((issue) => issue.tone === 'danger')
						? 'danger'
						: overview.stats.issues.length > 0
							? 'warning'
							: 'success'}
				>
					{overview.stats.issues.length}
				</Badge>
			</div>
			{#if overview.stats.issues.length === 0}
				<p class="mt-3 text-sm text-slate-500 dark:text-slate-400">
					No warnings or failed runs in the recent history.
				</p>
			{:else}
				<ul class="mt-3 space-y-2 text-sm">
					{#each overview.stats.issues as issue (issue.id)}
						<li>
							<a
								href={issue.href}
								class="block rounded-lg border p-3 transition {issue.tone === 'danger'
									? 'border-rose-200 hover:bg-rose-50 dark:border-rose-500/30 dark:hover:bg-rose-500/10'
									: 'border-amber-200 hover:bg-amber-50 dark:border-amber-500/30 dark:hover:bg-amber-500/10'}"
							>
								<div class="flex flex-wrap items-center justify-between gap-2">
									<span class="flex flex-wrap items-center gap-2">
										<Badge variant={issue.tone}>{issue.kind === 'job' ? 'Job' : 'Backup'}</Badge>
										<span class="font-medium">{issue.name}</span>
									</span>
									<span class="font-mono text-xs text-slate-500 dark:text-slate-400">{issue.status}</span>
								</div>
								{#if issue.warnings.length > 0}
									<ul class="mt-1 list-disc space-y-0.5 pl-4 text-xs text-slate-600 dark:text-slate-300">
										{#each issue.warnings as warning, warningIndex (warningIndex)}
											<li class="break-words">{warning}</li>
										{/each}
									</ul>
									{#if extraIssueMessage(issue)}
										<p class="mt-1 break-words text-xs text-slate-600 dark:text-slate-300">
											{extraIssueMessage(issue)}
										</p>
									{/if}
								{:else}
									<p class="mt-1 break-words text-xs text-slate-600 dark:text-slate-300">{issue.message}</p>
								{/if}
								<p class="mt-1 text-xs text-slate-500 dark:text-slate-400">
									{formatIssueTime(issue.timestamp)} · Open run →
								</p>
							</a>
						</li>
					{/each}
				</ul>
			{/if}
		</Card>
	</div>

	<Card class="p-6">
		<h2 class="text-lg font-semibold">Automation</h2>
		<p class="mt-2 text-sm text-slate-500 dark:text-slate-400">
			Backups and jobs own their embedded cron schedules. Hooks notify external systems at lifecycle boundaries.
		</p>
		<div class="mt-4 grid gap-3 sm:grid-cols-3">
			<a class="rounded-xl border border-slate-200 p-4 transition hover:border-indigo-300 hover:bg-indigo-50/50 dark:border-slate-800 dark:hover:border-indigo-500/40 dark:hover:bg-indigo-500/5" href="/sources">
				<p class="text-sm font-semibold">Sources</p>
				<p class="mt-1 text-xs text-slate-500 dark:text-slate-400">Named directory groups selected from the server tree.</p>
			</a>
			<a class="rounded-xl border border-slate-200 p-4 transition hover:border-indigo-300 hover:bg-indigo-50/50 dark:border-slate-800 dark:hover:border-indigo-500/40 dark:hover:bg-indigo-500/5" href="/backups">
				<p class="text-sm font-semibold">Backups</p>
				<p class="mt-1 text-xs text-slate-500 dark:text-slate-400">Bound sources, retention and embedded cron triggers.</p>
			</a>
			<a class="rounded-xl border border-slate-200 p-4 transition hover:border-indigo-300 hover:bg-indigo-50/50 dark:border-slate-800 dark:hover:border-indigo-500/40 dark:hover:bg-indigo-500/5" href="/jobs">
				<p class="text-sm font-semibold">Jobs</p>
				<p class="mt-1 text-xs text-slate-500 dark:text-slate-400">Workflow definitions, approvals and hook warnings.</p>
			</a>
			<a class="rounded-xl border border-slate-200 p-4 transition hover:border-indigo-300 hover:bg-indigo-50/50 dark:border-slate-800 dark:hover:border-indigo-500/40 dark:hover:bg-indigo-500/5" href="/hooks">
				<p class="text-sm font-semibold">Hooks</p>
				<p class="mt-1 text-xs text-slate-500 dark:text-slate-400">Generic HTTP notifications with a sealed shared secret.</p>
			</a>
		</div>
	</Card>
</div>
