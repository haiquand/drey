<script lang="ts">
	import Button from './Button.svelte';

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
		try {
			if (typeof navigator !== 'undefined' && navigator.clipboard?.writeText) {
				await navigator.clipboard.writeText(value);
			} else if (typeof document !== 'undefined') {
				const area = document.createElement('textarea');
				area.value = value;
				area.style.position = 'fixed';
				area.style.opacity = '0';
				document.body.appendChild(area);
				area.select();
				document.execCommand('copy');
				area.remove();
			}
			copied = true;
			if (timer) clearTimeout(timer);
			timer = setTimeout(() => (copied = false), 1500);
		} catch {
			copied = false;
		}
	}
</script>

<Button variant="ghost" size="sm" class={className} onclick={copy} title={`Copy ${value}`}>
	{copied ? 'Copied' : label}
</Button>
