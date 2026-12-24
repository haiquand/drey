<script lang="ts">
	import { Button } from '$lib/components/ui/button';
	import { copyTextToClipboard } from '$lib/components/clipboard';

	interface Props {
		value: string;
		label?: string;
		class?: string;
	}
	let { value, label = 'Copy', class: className = '' }: Props = $props();
	let copied = $state(false);
	let timer: ReturnType<typeof setTimeout> | null = null;

	async function copy(event?: MouseEvent): Promise<void> {
		event?.stopPropagation();
		if (!value) return;
		const ok = await copyTextToClipboard(value);
		copied = ok;
		if (ok) {
			if (timer) clearTimeout(timer);
			timer = setTimeout(() => (copied = false), 1500);
		}
	}
</script>

<Button variant="ghost" size="sm" class={className} onclick={copy} title={`Copy ${value}`}>
	{copied ? 'Copied' : label}
</Button>
