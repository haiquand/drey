<script lang="ts">
	import { Badge } from '$lib/components/ui/badge';
	import * as Card from '$lib/components/ui/card';

	interface Props {
		title: string;
		description: string;
		badge?: string;
	}
	let { title, description, badge = 'Coming soon' }: Props = $props();
</script>

<Card.Root class="p-6 md:p-8">
	<div class="flex flex-wrap items-start justify-between gap-4">
		<div>
			<h1 class="text-2xl font-semibold tracking-tight">{title}</h1>
			<p class="mt-2 max-w-2xl text-sm text-slate-500 dark:text-slate-400">{description}</p>
		</div>
		<Badge variant="secondary">{badge}</Badge>
	</div>
	<div class="mt-10 rounded-xl border border-dashed border-slate-300 p-10 text-center dark:border-slate-700">
		<p class="text-sm font-medium">Nothing here yet</p>
		<p class="mt-1 text-sm text-slate-500 dark:text-slate-400">
			Data will appear here once the feature is connected to the control plane API.
		</p>
	</div>
</Card.Root>
