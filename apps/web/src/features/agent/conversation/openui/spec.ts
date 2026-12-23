import { action, createLibrary, defineComponent, reactive } from '@openuidev/react-lang';
import type { ComponentRenderer } from '@openuidev/react-lang';
import { z } from 'zod/v4';

/**
 * Pure schema definitions for OMC's native Generative UI component library.
 *
 * Kept strictly free of DOM, CSS, or chart imports so `scripts/build/generate-openui-prompt.ts`
 * can import it directly under Node without bundling browser assets, and so the prompt vocabulary
 * stays 100% locked to the component schemas rendered in `library.tsx`.
 */

const noop: ComponentRenderer<any> = () => null;

export const ToneSchema = z.enum(['neutral', 'info', 'success', 'warning', 'danger']);
export const SizeSchema = z.enum(['caption', 'body', 'title']);
export const GapSchema = z.enum(['xs', 'sm', 'md', 'lg']);

export const CardHeaderSchema = z.object({
  title: z.string(),
  subtitle: z.string().optional(),
});

export const MetricSchema = z.object({
  label: z.string(),
  value: z.union([z.string(), z.number()]),
  delta: z.string().optional(),
  tone: ToneSchema.optional(),
  sublabel: z.string().optional(),
});

export const KpiGridSchema = z.object({
  items: z.array(z.any()),
});

export const TextSchema = z.object({
  content: z.string(),
  size: SizeSchema.optional(),
  tone: z.enum(['default', 'muted', 'accent', 'success', 'warning', 'danger']).optional(),
});

export const CalloutSchema = z.object({
  title: z.string(),
  description: z.string().optional(),
  tone: z.enum(['info', 'success', 'warning', 'danger']).optional(),
});

export const BadgeSchema = z.object({
  label: z.string(),
  tone: ToneSchema.optional(),
});

export const KeyValueSchema = z.object({
  label: z.string(),
  value: z.union([z.string(), z.number(), z.boolean()]),
  mono: z.boolean().optional(),
});

export const KeyValueListSchema = z.object({
  items: z.array(z.any()),
});

export const CodeBlockSchema = z.object({
  code: z.string(),
  language: z.string().optional(),
  title: z.string().optional(),
});

export const DividerSchema = z.object({});

export const StackSchema = z.object({
  children: z.array(z.any()),
  direction: z.enum(['row', 'column']).optional(),
  gap: GapSchema.optional(),
  align: z.enum(['start', 'center', 'end', 'stretch']).optional(),
  wrap: z.boolean().optional(),
});

export const ColSchema = z.object({
  label: z.string(),
  data: z.array(z.any()),
  type: z.enum(['string', 'number', 'currency', 'percent', 'code', 'status']).optional(),
});

export const TableSchema = z.object({
  columns: z.array(z.any()),
  sortable: z.boolean().optional(),
  searchable: z.boolean().optional(),
});

export const SeriesSchema = z.object({
  category: z.string(),
  values: z.array(z.number().nullable()),
});

export const LineChartSchema = z.object({
  labels: z.array(z.string()),
  series: z.array(z.any()),
  variant: z.enum(['linear', 'natural', 'step']).optional(),
  xLabel: z.string().optional(),
  yLabel: z.string().optional(),
  height: z.number().optional(),
});

export const BarChartSchema = z.object({
  labels: z.array(z.string()),
  series: z.array(z.any()),
  variant: z.enum(['grouped', 'stacked']).optional(),
  xLabel: z.string().optional(),
  yLabel: z.string().optional(),
  height: z.number().optional(),
});

export const SliceSchema = z.object({
  category: z.string(),
  value: z.number(),
});

export const PieChartSchema = z.object({
  slices: z.array(z.any()),
  variant: z.enum(['donut', 'pie']).optional(),
});

export const TabItemSchema = z.object({
  value: z.string(),
  label: z.string(),
  children: z.array(z.any()),
});

export const TabsSchema = z.object({
  items: z.array(z.any()),
});

export const AccordionItemSchema = z.object({
  value: z.string(),
  title: z.string(),
  children: z.array(z.any()),
});

export const AccordionSchema = z.object({
  items: z.array(z.any()),
});

export const ButtonSchema = z.object({
  label: z.string(),
  action: action().optional(),
  variant: z.enum(['primary', 'secondary', 'ghost', 'danger']).optional(),
  size: z.enum(['sm', 'md']).optional(),
});

export const ButtonsSchema = z.object({
  buttons: z.array(z.any()),
});

export const FollowUpSchema = z.object({
  label: z.string(),
  prompt: z.string().optional(),
});

export const FollowUpsSchema = z.object({
  items: z.array(z.any()),
});

export const SelectItemSchema = z.object({
  value: z.string(),
  label: z.string(),
});

export const InputSchema = z.object({
  name: z.string(),
  placeholder: z.string().optional(),
  value: reactive(z.string()).optional(),
  type: z.enum(['text', 'number']).optional(),
});

export const SelectSchema = z.object({
  name: z.string(),
  items: z.array(z.any()),
  placeholder: z.string().optional(),
  value: reactive(z.string()).optional(),
});

export const SwitchSchema = z.object({
  name: z.string(),
  label: z.string().optional(),
  checked: reactive(z.boolean()).optional(),
});

export const FormControlSchema = z.object({
  label: z.string(),
  input: z.any(),
  hint: z.string().optional(),
});

export const FormSchema = z.object({
  name: z.string(),
  buttons: z.any(),
  fields: z.array(z.any()),
});

export const CardSchema = z.object({
  children: z.array(z.any()),
  variant: z.enum(['default', 'sunk', 'clear']).optional(),
});

/** Schema-only library used by `pnpm openui:prompt` to emit compact OpenUI Lang instructions. */
export const omcPromptLibrary = createLibrary({
  root: 'Card',
  components: [
    defineComponent({ name: 'Card', props: CardSchema, description: 'Root container (write `root = Card([...])` first so layout streams immediately)', component: noop }),
    defineComponent({ name: 'CardHeader', props: CardHeaderSchema, description: 'Card title and optional subtitle', component: noop }),
    defineComponent({ name: 'Stack', props: StackSchema, description: 'Row or column layout container', component: noop }),
    defineComponent({ name: 'Tabs', props: TabsSchema, description: 'Tabbed panel switcher taking TabItem[]', component: noop }),
    defineComponent({ name: 'TabItem', props: TabItemSchema, description: 'One tab panel inside Tabs', component: noop }),
    defineComponent({ name: 'Accordion', props: AccordionSchema, description: 'Collapsible sections taking AccordionItem[]', component: noop }),
    defineComponent({ name: 'AccordionItem', props: AccordionItemSchema, description: 'One collapsible section inside Accordion', component: noop }),
    defineComponent({ name: 'Divider', props: DividerSchema, description: 'Subtle hairline divider', component: noop }),
    defineComponent({ name: 'KpiGrid', props: KpiGridSchema, description: 'Responsive grid of Metric tiles', component: noop }),
    defineComponent({ name: 'Metric', props: MetricSchema, description: 'Single KPI figure with optional delta and tone', component: noop }),
    defineComponent({ name: 'Text', props: TextSchema, description: 'Prose or inline Markdown text', component: noop }),
    defineComponent({ name: 'Callout', props: CalloutSchema, description: 'Highlighted notice or finding banner', component: noop }),
    defineComponent({ name: 'Badge', props: BadgeSchema, description: 'Compact status indicator with tone pip', component: noop }),
    defineComponent({ name: 'KeyValueList', props: KeyValueListSchema, description: 'Aligned label-value rows taking KeyValue[]', component: noop }),
    defineComponent({ name: 'KeyValue', props: KeyValueSchema, description: 'One label-value pair (set mono=true for IDs/models/paths)', component: noop }),
    defineComponent({ name: 'CodeBlock', props: CodeBlockSchema, description: 'Monospace code or config snippet with copy button', component: noop }),
    defineComponent({ name: 'Table', props: TableSchema, description: 'Sortable, searchable data table taking Col[]', component: noop }),
    defineComponent({ name: 'Col', props: ColSchema, description: 'One column of Table (label, array of cell values, optional format type)', component: noop }),
    defineComponent({ name: 'LineChart', props: LineChartSchema, description: 'Time-series or trend line chart (labels, Series[])', component: noop }),
    defineComponent({ name: 'BarChart', props: BarChartSchema, description: 'Grouped or stacked bar chart (labels, Series[])', component: noop }),
    defineComponent({ name: 'Series', props: SeriesSchema, description: 'Named numeric series for LineChart or BarChart', component: noop }),
    defineComponent({ name: 'PieChart', props: PieChartSchema, description: 'Donut or pie share breakdown taking Slice[]', component: noop }),
    defineComponent({ name: 'Slice', props: SliceSchema, description: 'Named slice for PieChart', component: noop }),
    defineComponent({ name: 'Buttons', props: ButtonsSchema, description: 'Horizontal group of Button controls', component: noop }),
    defineComponent({ name: 'Button', props: ButtonSchema, description: 'Action button (@ToAssistant, @Run, @Set, @Reset, or web URL)', component: noop }),
    defineComponent({ name: 'FollowUps', props: FollowUpsSchema, description: 'Suggested follow-up pills taking FollowUp[]', component: noop }),
    defineComponent({ name: 'FollowUp', props: FollowUpSchema, description: 'One follow-up prompt chip', component: noop }),
    defineComponent({ name: 'Form', props: FormSchema, description: 'Interactive form (for prompt_openui only)', component: noop }),
    defineComponent({ name: 'FormControl', props: FormControlSchema, description: 'Labeled form field with optional hint', component: noop }),
    defineComponent({ name: 'Input', props: InputSchema, description: 'Text or number input bound to form state or $var', component: noop }),
    defineComponent({ name: 'Select', props: SelectSchema, description: 'Dropdown select taking SelectItem[]', component: noop }),
    defineComponent({ name: 'SelectItem', props: SelectItemSchema, description: 'Option inside Select', component: noop }),
    defineComponent({ name: 'Switch', props: SwitchSchema, description: 'Boolean toggle inside Form or filter bar', component: noop }),
  ],
  componentGroups: [
    { name: 'Layout', components: ['Card', 'CardHeader', 'Stack', 'Tabs', 'TabItem', 'Accordion', 'AccordionItem', 'Divider'] },
    { name: 'Content & KPIs', components: ['KpiGrid', 'Metric', 'Text', 'Callout', 'Badge', 'KeyValueList', 'KeyValue', 'CodeBlock'] },
    { name: 'Charts & Tables', components: ['Table', 'Col', 'LineChart', 'BarChart', 'Series', 'PieChart', 'Slice'] },
    { name: 'Actions & Forms', components: ['Buttons', 'Button', 'FollowUps', 'FollowUp', 'Form', 'FormControl', 'Input', 'Select', 'SelectItem', 'Switch'] },
  ],
});
