import { brandMarkPaths } from '../../assets/brand/markup';

/**
 * The sign-in page's signal field: the OMC mark drawn in particles, and the traffic that passes
 * through it. The mark's height is cut into channels, one per row of particles. Each channel's
 * streams converge on its row from across the page in the routing map's lane shape - horizontal
 * S-curves - and stop at the mark's left edge; inside, the same signals run on as light along that
 * row of particles; at the right edge they leave as streams again and fan out. A channel's train
 * keeps one spacing and one speed throughout, so a signal is one continuous thing: a streak, then a
 * light crossing the mark, then a streak again. The mark is the gateway, and its own particles are
 * what the traffic lights up.
 *
 * Every position is computed by the GPU from a few uniforms: the lanes and the mark's particles
 * are uploaded once, and a frame sets uniforms and issues two draws, so the main thread does no
 * per-particle work. Coordinates are CSS pixels of the page, y downward.
 */

/** Rows of the mark, each carrying its own train of signals. */
const CHANNELS = 18;
/** Signals in one channel's train, evenly spaced along its whole path. */
const PER_CHANNEL = 20;
const MARK_COUNT = 1800;
/**
 * The share of signals and of the mark's particles drawn on each ground. A light ground shows every
 * particle as ink, which weighs more than the same particle as light, so it draws fewer of both.
 */
const DENSITY = { dark: { signals: 1, mark: 1 }, light: { signals: 0.6, mark: 0.75 } } as const;
/** How far off-page a lane starts and ends, so a signal enters and leaves rather than appearing. */
export const LANE_MARGIN = 90;
/** Request streaks that can be in flight at once, and rings of light; the shader holds a slot each. */
export const COURIER_SLOTS = 12;
export const RING_SLOTS = 6;
export { CHANNELS as SIGNAL_CHANNELS };
const MAX_PIXEL_RATIO = 2;
/** The resolution the mark is rasterised at to sample from: a few times finer than a particle. */
const MASK_SIZE = 240;

export interface SignalInks {
  ink: string;
  accent: string;
  ring: string;
  alarm: string;
  /** Dark grounds add light; a light ground lays ink. */
  isLight: boolean;
}

export interface SignalLayout {
  width: number;
  height: number;
  /** The mark's centre and half its size. */
  centreX: number;
  centreY: number;
  markHalf: number;
  /** Where the form's side ends: streams over the form are kept faint so the copy reads. */
  quietEdge: number;
  isRtl: boolean;
}

/** What Motion animates and the hand moves, read once a frame. */
export interface SignalInputs {
  /** Seconds the traffic has flowed, already scaled by its speed. */
  flow: number;
  /** Seconds the mark has breathed. */
  churn: number;
  /** 0 to 1 as the field first appears. */
  intro: number;
  /** 1 when the mark is whole, 0 when its particles are a loose cloud. */
  form: number;
  /** 0 to 1 while a key is checked: the traffic runs faster and brighter. */
  energy: number;
  /** Up to 1 when a key was just refused, fading to 0. */
  alarm: number;
  /** 0 to 1 while the key is shown: the gate opens and the current through the mark brightens. */
  open: number;
  /** A refused key's shake, in px. */
  shake: number;
  /** The pointer in page px, whether it is on the page (0 to 1), and how hard it is pressed. */
  pointerX: number;
  pointerY: number;
  pointerForce: number;
  press: number;
  /** Per ring slot: x, y, seconds since it started, strength. */
  rings: Float32Array;
  /** Per streak slot: its channel and its progress along the whole path (negative when idle). */
  couriers: Float32Array;
}

export type MarkPart = 'ink' | 'accent' | undefined;

/**
 * Samples particles from the mark's two outlines. Edges are always kept and the inside thinned, so
 * the mark reads by its contours the way a drawing in dots does, rather than as a flat fill.
 * Returns x, y in [-1, 1] (y downward) and 1 per particle of the accent reading.
 */
export function sampleMark(partAt: (x: number, y: number) => MarkPart, count: number, random = Math.random) {
  const points = new Float32Array(count * 2);
  const isAccent = new Uint8Array(count);
  const EDGE = 1.2;
  let found = 0;
  for (let attempt = 0; found < count && attempt < count * 40; attempt++) {
    const x = 2 + random() * 60;
    const y = 2 + random() * 60;
    const part = partAt(x, y);
    if (!part) continue;
    const isEdge = partAt(x + EDGE, y) !== part || partAt(x - EDGE, y) !== part || partAt(x, y + EDGE) !== part || partAt(x, y - EDGE) !== part;
    if (!isEdge && random() > 0.2) continue;
    points[found * 2] = (x - 32) / 30;
    points[found * 2 + 1] = (y - 32) / 30;
    isAccent[found] = part === 'accent' ? 1 : 0;
    found++;
  }
  return { points: points.subarray(0, found * 2), isAccent: isAccent.subarray(0, found) };
}

/** The mark rasterised once, so sampling it is a table lookup rather than a geometry query. */
function rasterMark(): (x: number, y: number) => MarkPart {
  const canvas = document.createElement('canvas');
  canvas.width = MASK_SIZE;
  canvas.height = MASK_SIZE;
  const context = canvas.getContext('2d', { willReadFrequently: true })!;
  const scale = MASK_SIZE / 60;
  context.setTransform(scale, 0, 0, scale, -2 * scale, -2 * scale);
  const paths = brandMarkPaths();
  context.fillStyle = '#f00';
  context.fill(new Path2D(paths.ink));
  context.fillStyle = '#00f';
  context.fill(new Path2D(paths.accent));
  const pixels = context.getImageData(0, 0, MASK_SIZE, MASK_SIZE).data;
  return (x, y) => {
    const column = Math.floor((x - 2) * scale);
    const row = Math.floor((y - 2) * scale);
    if (column < 0 || row < 0 || column >= MASK_SIZE || row >= MASK_SIZE) return undefined;
    const offset = (row * MASK_SIZE + column) * 4;
    return pixels[offset] > 127 ? 'ink' : pixels[offset + 2] > 127 ? 'accent' : undefined;
  };
}

function hash(index: number, salt: number): number {
  let h = Math.imul(index ^ salt, 2654435761);
  h = Math.imul(h ^ (h >>> 15), 2246822519);
  return ((h ^ (h >>> 13)) >>> 0) / 4294967296;
}

/** Any CSS colour the page resolves, as 0-1 RGB for the shader: the browser does the parsing. */
function rgbOf(color: string): [number, number, number] {
  const canvas = document.createElement('canvas');
  canvas.width = 1;
  canvas.height = 1;
  const context = canvas.getContext('2d', { willReadFrequently: true })!;
  context.fillStyle = color;
  context.fillRect(0, 0, 1, 1);
  const [r, g, b] = context.getImageData(0, 0, 1, 1).data;
  return [r / 255, g / 255, b / 255];
}

// Kinds: 0 a signal's streak, 1 a ring particle of the mark, 2 a reading particle, 3 a request streak.
// a_lane - streak: entry height, exit height, channel, place in its train; mark: x, y, cloud angle,
// cloud radius; request: its slot. a_meta: seed, which end of a streak, accent or not, kind.
const VERTEX = `
attribute vec4 a_lane;
attribute vec4 a_meta;
uniform vec2 u_view;
uniform vec3 u_mark;
uniform float u_quiet;
uniform float u_rtl;
uniform float u_flow;
uniform float u_churn;
uniform float u_intro;
uniform float u_form;
uniform float u_energy;
uniform float u_alarm;
uniform float u_open;
uniform float u_shake;
uniform float u_light;
uniform vec2 u_density;
uniform vec4 u_pointer;
uniform vec4 u_rings[${RING_SLOTS}];
uniform vec2 u_couriers[${COURIER_SLOTS}];
uniform float u_point;
uniform vec3 u_ink;
uniform vec3 u_accent;
uniform vec3 u_ring;
uniform vec3 u_alarmInk;
varying vec4 v_color;

const float MARGIN = ${LANE_MARGIN.toFixed(1)};
const float CHANNELS = ${CHANNELS.toFixed(1)};
const float PER_CHANNEL = ${PER_CHANNEL.toFixed(1)};

float hash1(float n) { return fract(sin(n * 12.9898) * 43758.5453); }
float speedOf(float c) { return 70.0 + hash1(c + 1.0) * 110.0; }
float depthOf(float c) { return 0.45 + 0.55 * hash1(c + 13.0); }
float rowOf(float c) { return ((c + 0.5) / CHANNELS) * 2.0 - 1.0; }
float spanOf() { return u_view.x + 2.0 * MARGIN; }
/** Where a channel's train stands: a signal sits wherever PER_CHANNEL * (u - trainOf(c)) is whole. */
float trainOf(float c) { return u_flow * speedOf(c) / spanOf() + hash1(c + 7.0); }
float xOf(float u) { return mix(-MARGIN, u_view.x + MARGIN, u); }
/** Whether a channel's signal is drawn: one rule for its streak and for its light in the mark. */
float isDrawn(float c, float place) { return step(hash1(c * 31.0 + place * 1.7 + 5.0), u_density.x); }

// A lane: in from the left at its entry height to its row at the mark's left edge, straight through
// the mark on its row, out from the right edge to its exit height - horizontal S-curves either side.
// A side fans out only as far as its run allows, so a short side bends as gently as a long one.
vec2 lanePoint(float x, float entry, float exit, float row) {
  float left = u_mark.x - u_mark.z;
  float right = u_mark.x + u_mark.z;
  float rowY = u_mark.y + row * u_mark.z;
  float s = 0.0;
  float outer = rowY;
  if (x < left) {
    float run = left + MARGIN;
    s = clamp((left - x) / run, 0.0, 1.0);
    outer = rowY + entry * min(u_view.y * 0.6, run * 0.5);
  } else if (x > right) {
    float run = u_view.x - right + MARGIN;
    s = clamp((x - right) / run, 0.0, 1.0);
    outer = rowY + exit * min(u_view.y * 0.6, run * 0.5);
  }
  return vec2(x, mix(rowY, outer, s * s * (3.0 - 2.0 * s)));
}

/** 1 inside the mark's span, where a signal travels as light on the mark rather than as a streak. */
float within(float x) {
  // smoothstep needs its edges in ascending order; a falling edge is one minus a rising one.
  return smoothstep(u_mark.x - u_mark.z - 6.0, u_mark.x - u_mark.z + 2.0, x)
    * (1.0 - smoothstep(u_mark.x + u_mark.z - 2.0, u_mark.x + u_mark.z + 6.0, x));
}

/** A travelling light at offset px from its head: a bright head and a softer tail behind it. */
float comet(float px, float tail) {
  return px > 0.0 ? exp(-px * px / 30.0) : exp(-px * px / (tail * tail)) * 0.7;
}

/** The hand's light at q - a soft pool under the pointer, wider and brighter while pressed - and
 * the rings of light that clicks and form events send out. Light only: nothing moves. */
float handLight(vec2 q) {
  vec2 away = q - u_pointer.xy;
  float radius = 120.0 * (1.0 + 0.35 * u_pointer.w);
  float lit = exp(-dot(away, away) / (radius * radius)) * u_pointer.z * (0.6 + 0.6 * u_pointer.w);
  for (int index = 0; index < ${RING_SLOTS}; index++) {
    vec4 ring = u_rings[index];
    float edge = length(q - ring.xy) - ring.z * 620.0;
    lit += exp(-edge * edge / 700.0) * ring.w * exp(-ring.z * 2.2);
  }
  return lit;
}

void main() {
  float kind = a_meta.w;
  vec2 at;
  vec3 ink;
  float alpha;
  if (kind < 0.5 || kind > 2.5) {
    float isTail = a_meta.y;
    float channel;
    float entry;
    float exit;
    float u;
    float trail;
    float span = spanOf();
    if (kind < 0.5) {
      channel = a_lane.z;
      entry = a_lane.x;
      exit = a_lane.y;
      u = fract(a_lane.w / PER_CHANNEL + trainOf(channel));
      alpha = isDrawn(channel, a_lane.w);
      trail = (14.0 + 26.0 * depthOf(channel)) * (1.0 + u_energy) / span;
      ink = mix(u_ink, u_accent, a_meta.z);
      alpha *= (0.06 + 0.12 * depthOf(channel) + 0.12 * a_meta.z) * (1.0 + u_energy * 1.4);
    } else {
      // A request sent by the form: a bright streak on its channel, across the whole page.
      vec2 courier = u_couriers[int(a_lane.x)];
      channel = courier.x;
      entry = hash1(channel * 3.1 + a_lane.x) * 2.0 - 1.0;
      exit = hash1(channel * 5.7 + a_lane.x) * 2.0 - 1.0;
      u = courier.y;
      trail = 90.0 / span;
      ink = u_accent;
      alpha = (u >= 0.0 && u <= 1.0) ? 0.95 : 0.0;
    }
    // A tail behind the page's left edge stays at its head rather than wrapping across the page.
    float tailU = u - trail < 0.0 ? u : u - trail;
    float x = xOf(isTail > 0.5 ? tailU : u);
    at = lanePoint(x, entry, exit, rowOf(channel));
    float edgeX = x < u_mark.x ? u_mark.x - u_mark.z : u_mark.x + u_mark.z;
    float fromEdge = (x - edgeX) / (u_mark.z * 1.4);
    float approach = exp(-fromEdge * fromEdge);
    float edges = smoothstep(-MARGIN, 40.0, x) * (1.0 - smoothstep(u_view.x - 40.0, u_view.x + MARGIN, x));
    // Everything drawn behind the form - traffic, a request leaving it, the hand's light - stays
    // faint, so the form's text and focus ring keep their contrast; it brightens past the form.
    float quietX = mix(x, u_view.x - x, u_rtl);
    float quietEdge = mix(u_quiet, u_view.x - u_quiet, u_rtl);
    float quiet = mix(0.3, 1.0, smoothstep(quietEdge - 160.0, quietEdge + 40.0, quietX));
    if (kind < 0.5) alpha *= 1.0 + approach * (1.8 + u_open);
    alpha *= edges * (1.0 - within(x)) * (1.0 - isTail);
    alpha += handLight(at) * 0.3 * (1.0 - isTail) * (1.0 - within(x));
    alpha *= quiet;
    ink = mix(ink, u_alarmInk, u_alarm * approach * 0.8);
  } else {
    // A mark particle: between its place in a loose cloud and its place on the mark, lit by the
    // signals crossing its row, the requests the form sends, and the hand.
    float channel = clamp(floor((a_lane.y + 1.0) * 0.5 * CHANNELS), 0.0, CHANNELS - 1.0);
    vec2 home = u_mark.xy + a_lane.xy * u_mark.z;
    float breath = (1.0 - u_open) * 0.8;
    home += vec2(sin(u_churn * 0.5 + a_meta.x * 40.0), cos(u_churn * 0.45 + a_meta.x * 30.0)) * breath;
    float angle = a_lane.z + u_churn * (0.5 + a_meta.x * 0.6);
    vec2 cloud = u_mark.xy + vec2(cos(angle), sin(angle) * 0.8) * a_lane.w * u_mark.z * 1.35;
    at = mix(cloud, home, u_form) + vec2(u_shake, 0.0);

    float span = spanOf();
    float position = PER_CHANNEL * ((home.x + MARGIN) / span - trainOf(channel));
    float lead = fract(position + 0.5) - 0.5;
    // The nearest signal's place in its train, so a signal that is not drawn outside the mark is
    // not drawn inside it either.
    float place = mod(floor(position + 0.5), PER_CHANNEL);
    float tail = 18.0 + 26.0 * depthOf(channel);
    float current = comet(lead * span / PER_CHANNEL, tail) * isDrawn(channel, place) * u_form * (0.5 + 0.6 * u_open + 0.5 * u_energy);
    float request = 0.0;
    for (int index = 0; index < ${COURIER_SLOTS}; index++) {
      vec2 courier = u_couriers[index];
      if (courier.y >= 0.0 && abs(courier.x - channel) < 0.5) request += comet(home.x - xOf(courier.y), 90.0);
    }
    float lit = handLight(at);
    float twinkle = mix(0.8 + 0.2 * sin(u_churn * 1.4 + a_meta.x * 90.0), 1.0, u_open * 0.8);
    // The mark rests a little dim so the traffic crossing it is what lights it.
    alpha = (0.3 + 0.26 * u_form) * twinkle * (kind > 1.5 ? 1.15 : 1.0) + current * 0.85 + request * 0.95 + lit * mix(0.4, 0.6, u_light);
    alpha *= step(a_meta.x, u_density.y);
    ink = mix(kind > 1.5 ? u_accent : u_ring, u_accent, clamp(current * 0.8 + request + lit * 0.6, 0.0, 1.0));
    ink = mix(ink, u_alarmInk, clamp(u_alarm, 0.0, 1.0) * 0.85);
  }
  gl_Position = vec4(at.x / u_view.x * 2.0 - 1.0, 1.0 - at.y / u_view.y * 2.0, 0.0, 1.0);
  // A light ground shows a particle as ink. A hairline needs more weight to read than a speck of
  // light does; the mark's dots need only a little, or the stipple turns to grit.
  bool isLine = kind < 0.5 || kind > 2.5;
  gl_PointSize = u_point * mix(1.0, 1.08, u_light);
  float a = clamp(alpha * u_intro * mix(1.0, isLine ? 1.35 : 1.15, u_light), 0.0, 1.0);
  v_color = vec4(ink * a, a);
}
`;

const FRAGMENT = `
precision mediump float;
varying vec4 v_color;
void main() { gl_FragColor = v_color; }
`;

export interface SignalPainter {
  resize: (layout: SignalLayout) => void;
  setInks: (inks: SignalInks) => void;
  paint: (inputs: SignalInputs) => void;
  dispose: () => void;
}

function compile(gl: WebGLRenderingContext, type: number, source: string): WebGLShader | null {
  const shader = gl.createShader(type);
  if (!shader) return null;
  gl.shaderSource(shader, source);
  gl.compileShader(shader);
  if (gl.getShaderParameter(shader, gl.COMPILE_STATUS)) return shader;
  gl.deleteShader(shader);
  return null;
}

/** A painter on `canvas`, or undefined where WebGL is unavailable and the page keeps its plain ground. */
export function createSignalPainter(canvas: HTMLCanvasElement, initialInks: SignalInks): SignalPainter | undefined {
  // A document without WebGL (a test's jsdom) keeps the page's plain ground.
  if (typeof WebGLRenderingContext === 'undefined') return undefined;
  const gl = canvas.getContext('webgl', { alpha: true, antialias: true, premultipliedAlpha: true, powerPreference: 'low-power' });
  if (!gl) return undefined;
  const vertex = compile(gl, gl.VERTEX_SHADER, VERTEX);
  const fragment = compile(gl, gl.FRAGMENT_SHADER, FRAGMENT);
  const program = gl.createProgram();
  // A painter that cannot be built gives back what it took, since no one can dispose of it.
  const giveUp = () => {
    gl.deleteProgram(program);
    gl.deleteShader(vertex);
    gl.deleteShader(fragment);
    return undefined;
  };
  if (!vertex || !fragment || !program) return giveUp();
  gl.attachShader(program, vertex);
  gl.attachShader(program, fragment);
  gl.linkProgram(program);
  if (!gl.getProgramParameter(program, gl.LINK_STATUS)) return giveUp();
  gl.useProgram(program);

  // Two vertices per streak (head, tail), drawn as lines; one per mark particle, drawn as points.
  const mark = sampleMark(rasterMark(), MARK_COUNT);
  const markCount = mark.isAccent.length;
  const streams = CHANNELS * PER_CHANNEL;
  const lineVertices = (streams + COURIER_SLOTS) * 2;
  const data = new Float32Array((lineVertices + markCount) * 8);
  let offset = 0;
  const push = (values: number[]) => {
    data.set(values, offset);
    offset += 8;
  };
  for (let channel = 0; channel < CHANNELS; channel++) {
    for (let place = 0; place < PER_CHANNEL; place++) {
      const index = channel * PER_CHANNEL + place;
      const lane = [hash(index, 1) * 2 - 1, hash(index, 2) * 2 - 1, channel, place];
      const tone = hash(index, 6) < 0.18 ? 1 : 0;
      push([...lane, 0, 0, tone, 0]);
      push([...lane, 0, 1, tone, 0]);
    }
  }
  for (let slot = 0; slot < COURIER_SLOTS; slot++) {
    push([slot, 0, 0, 0, 0, 0, 1, 3]);
    push([slot, 0, 0, 0, 0, 1, 1, 3]);
  }
  for (let index = 0; index < markCount; index++) {
    push([
      mark.points[index * 2], mark.points[index * 2 + 1], hash(index, 7) * Math.PI * 2, 0.35 + hash(index, 8) * 0.65,
      hash(index, 9), 0, 0, mark.isAccent[index] ? 2 : 1,
    ]);
  }
  const buffer = gl.createBuffer();
  gl.bindBuffer(gl.ARRAY_BUFFER, buffer);
  gl.bufferData(gl.ARRAY_BUFFER, data, gl.STATIC_DRAW);
  const bytes = Float32Array.BYTES_PER_ELEMENT;
  for (const [name, start] of [['a_lane', 0], ['a_meta', 4]] as const) {
    const location = gl.getAttribLocation(program, name);
    gl.enableVertexAttribArray(location);
    gl.vertexAttribPointer(location, 4, gl.FLOAT, false, 8 * bytes, start * bytes);
  }

  const u = Object.fromEntries(
    ['u_view', 'u_mark', 'u_quiet', 'u_rtl', 'u_flow', 'u_churn', 'u_intro', 'u_form', 'u_energy', 'u_alarm', 'u_open', 'u_shake', 'u_light',
      'u_density', 'u_pointer', 'u_rings', 'u_couriers', 'u_point', 'u_ink', 'u_accent', 'u_ring', 'u_alarmInk']
      .map((name) => [name, gl.getUniformLocation(program, name)]),
  );
  gl.enable(gl.BLEND);
  gl.disable(gl.DEPTH_TEST);

  let ratio = 1;
  let layout: SignalLayout | undefined;

  const setInks = (inks: SignalInks) => {
    gl.uniform1f(u.u_light, inks.isLight ? 1 : 0);
    const density = DENSITY[inks.isLight ? 'light' : 'dark'];
    gl.uniform2f(u.u_density, density.signals, density.mark);
    gl.uniform3fv(u.u_ink, rgbOf(inks.ink));
    gl.uniform3fv(u.u_accent, rgbOf(inks.accent));
    gl.uniform3fv(u.u_ring, rgbOf(inks.ring));
    gl.uniform3fv(u.u_alarmInk, rgbOf(inks.alarm));
    // Light adds on a dark ground; on a light one each particle is laid over what is under it.
    gl.blendFunc(gl.ONE, inks.isLight ? gl.ONE_MINUS_SRC_ALPHA : gl.ONE);
  };
  setInks(initialInks);

  return {
    resize(next) {
      layout = next;
      ratio = Math.min(MAX_PIXEL_RATIO, window.devicePixelRatio || 1);
      canvas.width = Math.round(next.width * ratio);
      canvas.height = Math.round(next.height * ratio);
      gl.viewport(0, 0, canvas.width, canvas.height);
      gl.uniform2f(u.u_view, next.width, next.height);
      gl.uniform3f(u.u_mark, next.centreX, next.centreY, next.markHalf);
      gl.uniform1f(u.u_quiet, next.quietEdge);
      gl.uniform1f(u.u_rtl, next.isRtl ? 1 : 0);
      gl.uniform1f(u.u_point, 1.6 * ratio);
    },
    setInks,
    paint(input) {
      if (!layout) return;
      gl.clearColor(0, 0, 0, 0);
      gl.clear(gl.COLOR_BUFFER_BIT);
      gl.uniform1f(u.u_flow, input.flow);
      gl.uniform1f(u.u_churn, input.churn);
      gl.uniform1f(u.u_intro, input.intro);
      gl.uniform1f(u.u_form, input.form);
      gl.uniform1f(u.u_energy, input.energy);
      gl.uniform1f(u.u_alarm, input.alarm);
      gl.uniform1f(u.u_open, input.open);
      gl.uniform1f(u.u_shake, input.shake);
      gl.uniform4f(u.u_pointer, input.pointerX, input.pointerY, input.pointerForce, input.press);
      gl.uniform4fv(u.u_rings, input.rings);
      gl.uniform2fv(u.u_couriers, input.couriers);
      gl.drawArrays(gl.LINES, 0, lineVertices);
      gl.drawArrays(gl.POINTS, lineVertices, markCount);
    },
    dispose() {
      gl.deleteBuffer(buffer);
      gl.deleteProgram(program);
      gl.deleteShader(vertex);
      gl.deleteShader(fragment);
    },
  };
}
