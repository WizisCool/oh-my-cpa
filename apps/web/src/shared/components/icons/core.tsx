import ArrowRight from 'kubai-icons-react/line/icons/arrow-right';
import Check from 'kubai-icons-react/line/icons/check';
import ChevronRight from 'kubai-icons-react/line/icons/chevron-right';
import Copy from 'kubai-icons-react/line/icons/copy';
import Globe from 'kubai-icons-react/line/icons/globe';
import Lock from 'kubai-icons-react/line/icons/lock';
import Monitor from 'kubai-icons-react/line/icons/monitor';
import Moon from 'kubai-icons-react/line/icons/moon';
import RotateCw from 'kubai-icons-react/line/icons/rotate-cw';
import Sun from 'kubai-icons-react/line/icons/sun';
import X from 'kubai-icons-react/line/icons/x';
import { createIcon } from './factory';

// Icons imported by the startup shell (AuthGate, PreferenceMenus, Notice, CopyButton, ShellLoading).
export const ArrowRightOutlined = /*#__PURE__*/ createIcon(ArrowRight, 'omc-icon-arrow-right');
export const CheckOutlined = /*#__PURE__*/ createIcon(Check, 'omc-icon-check');
export const CloseOutlined = /*#__PURE__*/ createIcon(X, 'omc-icon-close');
export const CopyOutlined = /*#__PURE__*/ createIcon(Copy, 'omc-icon-copy');
export const DesktopOutlined = /*#__PURE__*/ createIcon(Monitor, 'omc-icon-desktop');
export const GlobalOutlined = /*#__PURE__*/ createIcon(Globe, 'omc-icon-global');
export const LockOutlined = /*#__PURE__*/ createIcon(Lock, 'omc-icon-lock');
export const MoonOutlined = /*#__PURE__*/ createIcon(Moon, 'omc-icon-moon');
export const ReloadOutlined = /*#__PURE__*/ createIcon(RotateCw, 'omc-icon-reload');
export const RightOutlined = /*#__PURE__*/ createIcon(ChevronRight, 'omc-icon-right');
export const SunOutlined = /*#__PURE__*/ createIcon(Sun, 'omc-icon-sun');
