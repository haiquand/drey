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
	<div><h1 class="text-2xl font-semibold tracking-tight">Overview</h1><p class="mt-2 text-sm text-slate-500 dark:text-slate-400">Your control plane is ready. Connect repositories, plans, and runs to populate this dashboard.</p></div>
	<div class="grid gap-4 sm:grid-cols-2 xl:grid-cols-4">
		{#each stats as stat}
			<Card class="p-5"><p class="text-sm text-slate-500 dark:text-slate-400">{stat.label}</p><p class="mt-2 text-3xl font-semibold">{stat.value}</p><Badge variant="muted" class="mt-4">Awaiting data</Badge></Card>
		{/each}
	</div>
	<Card class="p-6">
		<h2 class="text-lg font-semibold">Getting started</h2>
		<p class="mt-2 text-sm text-slate-500 dark:text-slate-400">Use the sidebar to browse repositories, plans, runs, and snapshot inventory. Authenticated requests use your admin token as a Bearer credential.</p>
		<div class="mt-4 flex flex-wrap gap-2"><Badge variant="success">Authenticated</Badge><Badge variant="muted">API ready</Badge><Badge variant="muted">Static SPA</Badge></div>
	</Card>
</div>
