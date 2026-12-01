import { clsx, type ClassValue } from 'clsx';
import { extendTailwindMerge } from 'tailwind-merge';

/*
 * tailwind-merge resolves conflicts by class group, and it reads a `text-*` it does not know as a
 * colour. The console's sizes are named by role (`index.css`), so they are declared here: left
 * unknown, a button's `text-body` would displace its `text-primary-foreground` and paint the label
 * in its own fill.
 */
const twMerge = extendTailwindMerge({
  extend: {
    theme: {
      text: ['caption', 'body', 'title', 'heading', 'figure', 'display'],
      tracking: ['caps', 'wide', 'tight'],
    },
  },
});

export function cn(...inputs: ClassValue[]): string {
  return twMerge(clsx(inputs));
}
