import { clsx, type ClassValue } from 'clsx';
import { extendTailwindMerge } from 'tailwind-merge';

/*
 * tailwind-merge resolves conflicts by class group, and it reads a `text-*` or `shadow-*` it does
 * not know as a colour. The console names its type, tracking and elevation steps by role
 * (`index.css`), so they are declared here: left unknown, a button's `text-body` would displace
 * its `text-primary-foreground`, and `shadow-none` or `shadow-field-warning` would fail to
 * replace `shadow-control` or `shadow-well`.
 *
 * Tailwind CSS v4 styles input placeholders through the `placeholder:` variant (`placeholder:text-*`)
 * rather than legacy `placeholder-*` utilities, while OMC uses global `.placeholder-*` skeleton
 * classes (such as `placeholder-list` + `placeholder-frame`). Clearing `placeholder-color` keeps
 * those skeleton classes from colliding while `placeholder:text-*` still merges via `text-color`.
 */
const twMerge = extendTailwindMerge({
  override: {
    classGroups: {
      'placeholder-color': [],
    },
  },
  extend: {
    theme: {
      text: ['caption', 'body', 'title', 'heading', 'figure', 'display'],
      tracking: ['caps', 'wide', 'tight'],
      shadow: [
        'edge',
        'raised',
        'selected',
        'float',
        'overlay',
        'control',
        'primary',
        'well',
        'field-hover',
        'field-focus',
        'field-invalid',
        'field-invalid-focus',
        'field-warning',
        'field-warning-focus',
        'focus',
      ],
    },
  },
});

export function cn(...inputs: ClassValue[]): string {
  return twMerge(clsx(inputs));
}
