/**
 * Single source of truth for floating and modal overlay stacking order.
 *
 * Values are applied through inline `style={{ zIndex }}` rather than Tailwind `z-[...]` classes so
 * `effectiveOverlayZIndex` and `hasHigherOpenOverlay` read the same computed z-index in both
 * browsers and jsdom tests.
 *
 * Backdrop-bearing layers (`sheet`, `modal`, `confirm`, `lightbox`, plus mobile `SheetContent`
 * surfaces riding on `popover` and `select`) place their backdrop at `z` and their viewport or
 * content at `z + 1`, so adjacent layers maintain a gap of at least 2.
 */
export const OVERLAY_Z = {
  /** Base sheets and `AppDrawer` (backdrop 1000, content 1001). */
  sheet: 1000,
  /** `AppModal` dialogs (backdrop 1020, viewport 1021). */
  modal: 1020,
  /** `Popover` and `TimeRangePicker` mobile bottom sheet (backdrop 1050, content 1051). */
  popover: 1050,
  /** `DropdownMenu` menus (1060). */
  dropdownMenu: 1060,
  /** `ConfirmDialogHost` alert dialogs (backdrop 1080, viewport 1081). */
  confirm: 1080,
  /** Agent image lightbox dialog (backdrop 1100, viewport 1101). */
  lightbox: 1100,
  /** `Toast` viewport (1120). */
  toast: 1120,
  /** `Select`, `Combobox`, `AutoComplete`, and `SearchSelect` mobile sheet (1150/1151) above modals and confirm dialogs. */
  select: 1150,
  /** `Tooltip` and delegated tooltip layers (1160). */
  tooltip: 1160,
} as const;

export type OverlayLayer = keyof typeof OVERLAY_Z;
