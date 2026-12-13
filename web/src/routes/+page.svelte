<script lang="ts">
	import Badge from '$lib/components/Badge.svelte';
	import Card from '$lib/components/Card.svelte';
	const stats = [
		{ label: 'Repositories', value: '—' },
		{ label: 'Plans', value: '—' },
		{ label: 'Runs', value: '—' },
		{ label: 'Snapshots', value: '—' }
	];
</script>

<div class="space-y-6">
	<div><h1 class="text-2xl font-semibold tracking-tight">Overview</h1><p class="mt-2 text-sm text-slate-500 dark:text-slate-400">Your control plane is ready. Connect repositories, plans, procedures, schedules and hooks to populate this dashboard.</p></div>
	<div class="grid gap-4 sm:grid-cols-2 xl:grid-cols-4">
		{#each stats as stat}
			<Card class="p-5"><p class="text-sm text-slate-500 dark:text-slate-400">{stat.label}</p><p class="mt-2 text-3xl font-semibold">{stat.value}</p><Badge variant="muted" class="mt-4">Awaiting data</Badge></Card>
		{/each}
	</div>
	<Card class="p-6">
		<h2 class="text-lg font-semibold">Automation</h2>
		<p class="mt-2 text-sm text-slate-500 dark:text-slate-400">Procedures orchestrate multi-step runs. Schedules activate them on a cron, and hooks notify external systems at lifecycle boundaries.</p>
		<div class="mt-4 grid gap-3 sm:grid-cols-3">
			<a class="rounded-xl border border-slate-200 p-4 transition hover:border-indigo-300 hover:bg-indigo-50/50 dark:border-slate-800 dark:hover:border-indigo-500/40 dark:hover:bg-indigo-500/5" href="/procedures">
				<p class="text-sm font-semibold">Procedures</p>
				<p class="mt-1 text-xs text-slate-500 dark:text-slate-400">Build graph/stages workflows, run them manually and resolve approvals.</p>
			</a>
			<a class="rounded-xl border border-slate-200 p-4 transition hover:border-indigo-300 hover:bg-indigo-50/50 dark:border-slate-800 dark:hover:border-indigo-500/40 dark:hover:bg-indigo-500/5" href="/schedules">
				<p class="text-sm font-semibold">Schedules</p>
				<p class="mt-1 text-xs text-slate-500 dark:text-slate-400">Cron triggers with timezones and skip/queue overlap policies.</p>
			</a>
			<a class="rounded-xl border border-slate-200 p-4 transition hover:border-indigo-300 hover:bg-indigo-50/50 dark:border-slate-800 dark:hover:border-indigo-500/40 dark:hover:bg-indigo-500/5" href="/hooks">
				<p class="text-sm font-semibold">Hooks</p>
				<p class="mt-1 text-xs text-slate-500 dark:text-slate-400">Generic HTTP notifications with a sealed shared secret.</p>
			</a>
		</div>
	</Card>
	<Card class="p-6">
		<h2 class="text-lg font-semibold">Getting started</h2>
		<p class="mt-2 text-sm text-slate-500 dark:text-slate-400">Use the sidebar to browse repositories, plans, runs, and snapshot inventory. Authenticated requests use your admin token as a Bearer credential.</p>
		<div class="mt-4 flex flex-wrap gap-2"><Badge variant="success">Authenticated</Badge><Badge variant="muted">API ready</Badge><Badge variant="muted">Static SPA</Badge></div>
	</Card>
</div>
