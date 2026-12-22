<script lang="ts">
	import type { Snippet } from 'svelte';
	import type { HTMLButtonAttributes } from 'svelte/elements';
	import {
		Button as UIButton,
		type ButtonProps,
		type ButtonSize,
		type ButtonVariant
	} from '$lib/components/ui/button';
	import { cn } from '$lib/utils';

	type Variant = 'primary' | 'secondary' | 'outline' | 'ghost' | 'danger';
	type Size = 'sm' | 'md' | 'lg';

	interface Props extends HTMLButtonAttributes {
		variant?: Variant;
		size?: Size;
		class?: string;
		children?: Snippet;
	}

	let { variant = 'primary', size = 'md', type = 'button', class: className = '', children, ...rest }: Props = $props();

	const variantMap: Record<Variant, ButtonVariant> = {
		primary: 'default',
		secondary: 'secondary',
		outline: 'outline',
		ghost: 'ghost',
		danger: 'destructive'
	};
	const sizeMap: Record<Size, ButtonSize> = {
		sm: 'sm',
		md: 'default',
		lg: 'lg'
	};
	const uiProps = $derived(rest as unknown as ButtonProps);
</script>

<UIButton
	{type}
	variant={variantMap[variant]}
	size={sizeMap[size]}
	class={cn(
		'rounded-full',
		variant === 'danger' && 'bg-rose-600 text-white hover:bg-rose-700',
		className
	)}
	{...uiProps}
>
	{@render children?.()}
</UIButton>
