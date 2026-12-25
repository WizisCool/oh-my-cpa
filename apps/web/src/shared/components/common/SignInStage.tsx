import React from 'react';
import { usePrefersReducedMotion } from '../../hooks/usePrefersReducedMotion';
import { useI18n } from '../../i18n';
import { SPRINGS, animate, useMotionValue } from '../../motion';
import { sharedResizeObserverHub } from '../../performance/resizeObserverHub';
import { useTheme } from '../../theme/ThemeContext';
import { COURIER_SLOTS, LANE_MARGIN, RING_SLOTS, SIGNAL_CHANNELS, createSignalPainter, type SignalPainter } from './signalPainter';
import styles from './SignInStage.module.css';

/**
 * The sign-in page's showcase: a signal field (`signalPainter.ts`). Traffic converges from across
 * the page on the OMC mark drawn in particles, runs through it as light along its rows and fans out
 * beyond it - the gateway every request passes through. The field lies under the whole page, faint
 * behind the form and full beside it, so form and mark are one composition.
 *
 * The hand is a light, never a force: the pointer's position reaches the GPU on the next frame,
 * with no spring between them, and the particles under it brighten without moving. A press widens
 * the light and a click sends a ring of it out. The form is answered in the same language: each
 * keystroke sends one request across the page and through the mark, showing the key opens the gate,
 * keeping the session and a new theme send a ring, and a new language re-writes the mark. Signing in
 * sends a burst of requests and quickens the traffic; a refused key shakes the mark and passes over
 * it in the refusal colour.
 *
 * Every answer can be interrupted by the next, however fast the reader is: a ring or a request
 * takes a slot of its own, so answers overlap rather than restart, and every value Motion animates
 * starts from where it stands and how fast it is moving. The slots are bounded: once all are in
 * flight, a new answer takes over the oldest, which is the one already furthest gone.
 *
 * It draws at full rate only while something is happening and at half rate when only the streams
 * flow; it stops while the page is hidden. Decorative and desktop-only: the parent does not mount
 * it on a narrow viewport, and it is hidden from assistive technology.
 */

export type SignInStageState = 'idle' | 'submitting' | 'failed';

/** Something the reader did on the form, which the field answers. `id` makes a repeat a new cue. */
export interface OrbCue {
  id: number;
  kind: 'key' | 'keep';
}

interface SignInStageProps {
  state: SignInStageState;
  failures: number;
  /** Whether the key is shown; a state rather than a cue, so a stage mounted later opens to match. */
  isKeyVisible: boolean;
  cue?: OrbCue;
}

/** The mark takes this share of the stage's smaller side, either side of its centre. */
const MARK_HALF_SHARE = 0.17;
/** How fast a request the form sends crosses the page, in px a second. */
const REQUEST_SPEED = 1500;
const RING = { keep: 0.8, theme: 0.9, language: 1, click: 1 } as const;
const GATHER = { type: 'spring', visualDuration: 0.7, bounce: 0 } as const;
/** How long after the last event the field keeps drawing at full rate, and its resting frame interval. */
const ACTIVE_MS = 1200;
const RESTING_FRAME_MS = 1000 / 30;

function readInks(probes: HTMLElement, isLight: boolean) {
  const colourOf = (name: string) => getComputedStyle(probes.querySelector(`[data-ink="${name}"]`)!).color;
  return { ink: colourOf('ink'), accent: colourOf('accent'), ring: colourOf('ring'), alarm: colourOf('alarm'), isLight };
}

export const SignInStage: React.FC<SignInStageProps> = ({ state, failures, isKeyVisible, cue }) => {
  const { theme, themeMode } = useTheme();
  const { lang, direction } = useI18n();
  const isReduced = usePrefersReducedMotion();
  const stageRef = React.useRef<HTMLElement>(null);
  const canvasRef = React.useRef<HTMLCanvasElement>(null);
  const probesRef = React.useRef<HTMLSpanElement>(null);
  const painterRef = React.useRef<SignalPainter | undefined>(undefined);
  const activeUntilRef = React.useRef(0);
  const wakeRef = React.useRef<() => void>(() => undefined);
  const measureRef = React.useRef<() => void>(() => undefined);
  const centreRef = React.useRef({ x: 0, y: 0 });
  const pointerRef = React.useRef({ x: -9999, y: -9999, isDown: false });
  const spanRef = React.useRef(1);
  const ringsRef = React.useRef(Array.from({ length: RING_SLOTS }, () => ({ x: 0, y: 0, startedAt: -Infinity, strength: 0 })));
  const couriersRef = React.useRef(Array.from({ length: COURIER_SLOTS }, () => ({ channel: 0, launchedAt: -Infinity })));

  const intro = useMotionValue(isReduced ? 1 : 0);
  const form = useMotionValue(isReduced ? 1 : 0);
  const energy = useMotionValue(0);
  const alarm = useMotionValue(0);
  const open = useMotionValue(isKeyVisible ? 1 : 0);
  const shake = useMotionValue(0);
  const press = useMotionValue(0);
  const pointerForce = useMotionValue(0);

  /** Something happened: draw at full rate for a while. */
  const stir = React.useCallback(() => {
    activeUntilRef.current = performance.now() + ACTIVE_MS;
    wakeRef.current();
  }, []);
  /** A ring of light from (x, y), in the slot of the ring that has faded most. */
  const ripple = React.useCallback((x: number, y: number, strength: number) => {
    if (isReduced) return;
    const slot = ringsRef.current.reduce((oldest, ring) => (ring.startedAt < oldest.startedAt ? ring : oldest));
    Object.assign(slot, { x, y, startedAt: performance.now(), strength });
    stir();
  }, [isReduced, stir]);
  /** A request crosses the page on one of the mark's channels, in the slot of the one furthest along. */
  const launch = React.useCallback(() => {
    if (isReduced) return;
    const slot = couriersRef.current.reduce((oldest, courier) => (courier.launchedAt < oldest.launchedAt ? courier : oldest));
    slot.channel = Math.floor(Math.random() * SIGNAL_CHANNELS);
    slot.launchedAt = performance.now();
    stir();
  }, [isReduced, stir]);

  React.useEffect(() => {
    const canvas = canvasRef.current;
    const stage = stageRef.current;
    const probes = probesRef.current;
    if (!canvas || !stage || !probes) return undefined;
    const painter = createSignalPainter(canvas, readInks(probes, document.documentElement.dataset.themeMode === 'light'));
    if (!painter) return undefined;
    painterRef.current = painter;
    let frame = 0;
    // A lost context leaves the page's plain ground; the field does not draw again until remounted.
    let isLost = false;
    let lastPaint = 0;
    let lastFrame = 0;
    let flow = 0;
    let churn = 0;
    const rings = new Float32Array(RING_SLOTS * 4);
    const couriers = new Float32Array(COURIER_SLOTS * 2);

    /** Paints a frame; true while anything the form or the hand sent is still on the page. */
    const paint = (now: number) => {
      const dt = lastFrame ? Math.min(0.1, (now - lastFrame) / 1000) : 0;
      lastFrame = now;
      const busy = energy.get();
      flow += dt * (1 + busy * 2.2);
      churn += dt;
      let isMoving = false;
      ringsRef.current.forEach((ring, slot) => {
        const age = (now - ring.startedAt) / 1000;
        rings.set([ring.x, ring.y, Math.max(0, age), age < 2.5 ? ring.strength : 0], slot * 4);
        if (age < 2.5) isMoving = true;
      });
      couriersRef.current.forEach((courier, slot) => {
        const progress = ((now - courier.launchedAt) / 1000) * REQUEST_SPEED / spanRef.current;
        couriers[slot * 2] = courier.channel;
        couriers[slot * 2 + 1] = progress <= 1.1 ? progress : -1;
        if (progress <= 1.1) isMoving = true;
      });
      const pointer = pointerRef.current;
      painter.paint({
        flow,
        churn,
        intro: intro.get(),
        form: form.get(),
        energy: busy,
        alarm: alarm.get(),
        open: open.get(),
        shake: shake.get(),
        pointerX: pointer.x,
        pointerY: pointer.y,
        pointerForce: pointerForce.get(),
        press: press.get(),
        rings,
        couriers,
      });
      return isMoving;
    };
    const isLive = () => !isReduced && document.visibilityState === 'visible';
    const tick = (now: number) => {
      frame = 0;
      if (!isLive() || isLost) return;
      if (now < activeUntilRef.current || now - lastPaint >= RESTING_FRAME_MS - 2) {
        lastPaint = now;
        if (paint(now)) activeUntilRef.current = Math.max(activeUntilRef.current, now + 100);
      }
      frame = requestAnimationFrame(tick);
    };
    const wakeUp = () => {
      if (frame || isLost || document.visibilityState !== 'visible') return;
      if (isLive()) {
        lastFrame = 0;
        frame = requestAnimationFrame(tick);
      } else {
        paint(performance.now());
      }
    };
    wakeRef.current = wakeUp;

    const measure = () => {
      const box = stage.getBoundingClientRect();
      centreRef.current = { x: box.left + box.width / 2, y: box.top + box.height / 2 };
      spanRef.current = window.innerWidth + 2 * LANE_MARGIN;
      painter.resize({
        width: window.innerWidth,
        height: window.innerHeight,
        centreX: centreRef.current.x,
        centreY: centreRef.current.y,
        markHalf: Math.min(box.width, box.height) * MARK_HALF_SHARE,
        quietEdge: document.documentElement.dir === 'rtl' ? box.right : box.left,
        isRtl: document.documentElement.dir === 'rtl',
      });
      if (!isLost && document.visibilityState === 'visible') paint(performance.now());
    };
    measureRef.current = measure;
    const stopResize = sharedResizeObserverHub.observe(stage, measure, { freezeOnTransition: false });
    window.addEventListener('resize', measure);

    // The hand, read straight into the next frame.
    const move = (event: PointerEvent) => {
      if (event.pointerType !== 'mouse' || isReduced) return;
      const pointer = pointerRef.current;
      pointer.x = event.clientX;
      pointer.y = event.clientY;
      if (pointerForce.get() < 1 && !pointerForce.isAnimating()) animate(pointerForce, 1, { duration: 0.12, ease: 'easeOut' });
      stir();
    };
    const leave = (event: PointerEvent) => {
      if (event.relatedTarget) return;
      animate(pointerForce, 0, { duration: 0.2, ease: 'easeOut' });
      stir();
    };
    window.addEventListener('pointermove', move, { passive: true });
    document.documentElement.addEventListener('pointerout', leave);
    document.addEventListener('visibilitychange', wakeUp);
    const lose = () => {
      isLost = true;
      cancelAnimationFrame(frame);
      frame = 0;
    };
    canvas.addEventListener('webglcontextlost', lose);
    // Under reduced motion there is no loop: a still frame is painted whenever what it shows changes.
    const unsubscribe = [form, energy, alarm, open, intro].map((value) => value.on('change', () => { if (!isLive()) wakeUp(); }));
    stir();
    return () => {
      cancelAnimationFrame(frame);
      stopResize();
      window.removeEventListener('resize', measure);
      window.removeEventListener('pointermove', move);
      document.documentElement.removeEventListener('pointerout', leave);
      document.removeEventListener('visibilitychange', wakeUp);
      canvas.removeEventListener('webglcontextlost', lose);
      unsubscribe.forEach((off) => off());
      wakeRef.current = () => undefined;
      measureRef.current = () => undefined;
      painter.dispose();
      painterRef.current = undefined;
    };
  }, [isReduced, intro, form, energy, alarm, open, shake, press, pointerForce, stir]);

  // Direction moves the column without resizing it; I18nProvider has already updated
  // document.documentElement.dir in its layout effect, so measure synchronously before the lang
  // effect dispatches its language-switch ripple.
  React.useEffect(() => {
    measureRef.current();
  }, [direction]);

  // The field appears and the mark gathers out of its cloud at once; a check loosens it again.
  React.useEffect(() => {
    if (isReduced) {
      intro.set(1);
      return undefined;
    }
    const control = animate(intro, 1, { duration: 0.5, ease: 'easeOut' });
    return () => control.stop();
  }, [isReduced, intro]);
  React.useEffect(() => {
    const isBusy = state === 'submitting';
    stir();
    if (isReduced) {
      form.set(isBusy ? 0.3 : 1);
      energy.set(isBusy ? 1 : 0);
      return undefined;
    }
    // Signing in sends a burst of requests and quickens the traffic; the mark itself stays whole.
    const burst = isBusy ? [0, 80, 160].map((delay) => window.setTimeout(launch, delay)) : [];
    if (form.get() < 1 && !form.isAnimating()) animate(form, 1, GATHER);
    const control = animate(energy, isBusy ? 1 : 0, { duration: isBusy ? 0.3 : 0.6, ease: 'easeOut' });
    const keepAwake = isBusy ? window.setInterval(stir, ACTIVE_MS / 2) : undefined;
    return () => {
      control.stop();
      burst.forEach((timer) => window.clearTimeout(timer));
      window.clearInterval(keepAwake);
    };
  }, [state, isReduced, form, energy, stir, launch]);

  // A refused key: the mark shakes once and passes through the refusal colour.
  React.useEffect(() => {
    if (state !== 'failed' || failures === 0) return undefined;
    stir();
    // Both start from where they stand: a second refusal mid-shake adds to the shake, and the flash
    // rises from whatever is left of the last one rather than jumping.
    animate(alarm, [alarm.get(), 1, 0], { duration: 0.9, times: [0, 0.12, 1], ease: ['easeOut', 'easeOut'] });
    if (!isReduced) animate(shake, 0, { type: 'spring', stiffness: 700, damping: 14, velocity: Math.max(-1400, shake.getVelocity() - 650) });
    return undefined;
  }, [state, failures, isReduced, alarm, shake, stir]);

  // What the reader does on the form. A cue acts once, by its id: the cue standing at mount, or one
  // seen again when the handlers are rebuilt, is not something the reader just did.
  const cueIdRef = React.useRef(cue?.id);
  React.useEffect(() => {
    if (!cue || cue.id === cueIdRef.current) return;
    cueIdRef.current = cue.id;
    const { x, y } = centreRef.current;
    if (cue.kind === 'key') launch();
    else ripple(x, y, RING.keep);
  }, [cue, launch, ripple]);

  // Showing the key opens the gate; hiding it closes it again, from wherever it stands.
  React.useEffect(() => {
    const target = isKeyVisible ? 1 : 0;
    if (open.get() === target && !open.isAnimating()) return undefined;
    if (isReduced) open.set(target);
    else animate(open, target, SPRINGS.settle);
    stir();
    return undefined;
  }, [isKeyVisible, isReduced, open, stir]);

  // A new theme: the field takes its inks and ripples once. Only a theme that differs from the last
  // one seen ripples, so mounting, or rebuilding the handlers, never does.
  const themeKey = `${theme}/${themeMode}`;
  const themeKeyRef = React.useRef(themeKey);
  React.useEffect(() => {
    if (!probesRef.current) return;
    painterRef.current?.setInks(readInks(probesRef.current, themeMode === 'light'));
    wakeRef.current();
    if (themeKeyRef.current === themeKey) return;
    themeKeyRef.current = themeKey;
    ripple(centreRef.current.x, centreRef.current.y, RING.theme);
  }, [theme, themeMode, themeKey, ripple]);

  // A new language re-writes the mark as the title is re-written beside it.
  const langRef = React.useRef(lang);
  React.useEffect(() => {
    if (langRef.current === lang) return;
    langRef.current = lang;
    ripple(centreRef.current.x, centreRef.current.y, RING.language);
    // A kick, not a keyframed dip: the spring starts from where the mark stands and how fast it is
    // already moving, so switching again mid-way carries on rather than starting over.
    if (!isReduced) animate(form, 1, { type: 'spring', stiffness: 170, damping: 15, velocity: Math.max(-9, form.getVelocity() - 5) });
  }, [lang, ripple, isReduced, form]);

  // A press beside the form widens the hand's light; letting go sends a ring of it out.
  const down = (event: React.PointerEvent<HTMLElement>) => {
    if (isReduced || event.button !== 0) return;
    pointerRef.current.isDown = true;
    animate(press, 1, { duration: 0.12, ease: 'easeOut' });
    stir();
  };
  const up = (event: React.PointerEvent<HTMLElement>) => {
    if (!pointerRef.current.isDown) return;
    pointerRef.current.isDown = false;
    animate(press, 0, { duration: 0.12, ease: 'easeOut' });
    ripple(event.clientX, event.clientY, RING.click);
  };

  return (
    <>
      <canvas ref={canvasRef} className={styles['field']} aria-hidden="true" />
      <aside
        ref={stageRef}
        className={styles['stage']}
        data-state={state}
        aria-hidden="true"
        onPointerDown={down}
        onPointerUp={up}
        onPointerLeave={up}
      >
        <span ref={probesRef} className={styles['probes']}>
          <span data-ink="ink" className={styles['ink-stream']} />
          <span data-ink="accent" className={styles['ink-accent']} />
          <span data-ink="ring" className={styles['ink-ring']} />
          <span data-ink="alarm" className={styles['ink-alarm']} />
        </span>
      </aside>
    </>
  );
};
