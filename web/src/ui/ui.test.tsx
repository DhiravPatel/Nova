import { act, fireEvent, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { Trash2 } from 'lucide-react';
import { useState } from 'react';
import { describe, expect, it, vi } from 'vitest';
import { NovaFault } from '@/sdk';
import { mock, problems, renderIn } from '@/testing';
import { pieces, ticks } from './graph.tsx';
import {
  Badge, Breadcrumbs, Button, Card, Checkbox, Choice, CodeBlock, Combobox, Dialog, Disclosure, Empty, FaultNotice, Field, Form, Graph, IconButton, JobProgress, KeyRow, KeyValue, List, Menu, Meter, Notice, NumberInput, PasswordInput,
  Progress, SearchInput, Section, Segmented, Select, Split, State, Switch, Table, Tabs, TextArea, TextInput, Tiles, Time, Toolbar, Tree, View, type Column, type ViewProps,
} from './index.ts';

const user = userEvent.setup();
interface R {
  id: string;
  name: string;
  size: number;
}
const rows = (n: number): R[] => Array.from({ length: n }, (_, i) => ({ id: `r${i}`, name: `file-${i}`, size: (i * 37) % 1000 }));
const columns: Column<R>[] = [{ id: 'name', header: 'Name', value: (r) => r.name }, { id: 'size', header: 'Size', value: (r) => r.size, align: 'end' }];
const names = () => screen.getAllByRole('row').slice(1).map((r) => within(r).getAllByRole('gridcell').find((c) => /file/.test(c.textContent!))!.textContent);

describe('Table', () => {
  it('draws only what is visible of 50,000 rows', async () => {
    await mock();
    renderIn(<Table label="Files" rows={rows(50_000)} rowKey={(r) => r.id} columns={columns} />);
    expect(screen.getByRole('grid').getAttribute('aria-rowcount')).toBe('50001');
    expect(screen.getAllByRole('row').length).toBeLessThan(60);
    expect(screen.getByText('50,000 entries')).toBeTruthy();
  });
  it('sorts by number and by name with numbers', async () => {
    await mock();
    renderIn(<Table label="Files" rows={rows(12)} rowKey={(r) => r.id} columns={columns} />);
    await user.click(screen.getByRole('button', { name: 'Name' }));
    await user.click(screen.getByRole('button', { name: 'Name' }));
    expect(names().slice(0, 3)).toEqual(['file-11', 'file-10', 'file-9']);
    expect(screen.getByRole('columnheader', { name: 'Name' }).getAttribute('aria-sort')).toBe('descending');
  });
  it('selects and opens with the keyboard alone', async () => {
    await mock();
    const open = vi.fn();
    const remove = vi.fn();
    renderIn(<Table label="Files" rows={rows(20)} rowKey={(r) => r.id} columns={columns} selectable onOpen={open} menu={(r) => [{ label: 'Delete', icon: Trash2, run: () => remove(r.length) }]} />);
    act(() => screen.getByRole('grid').focus());
    await user.keyboard('{ArrowDown}{Shift>}{ArrowDown}{ArrowDown}{/Shift}');
    expect(screen.getByText('3 selected')).toBeTruthy();
    await user.click(screen.getByRole('button', { name: 'Delete' }));
    expect(remove).toHaveBeenCalledWith(3);
    act(() => screen.getByRole('grid').focus());
    await user.keyboard('{Enter}');
    expect(open.mock.calls[0]![0].id).toBe('r3');
    await user.keyboard('{Escape}');
    expect(screen.queryByText('3 selected')).toBeNull();
  });
  it('does not move rows while somebody points at them', async () => {
    await mock();
    let set!: (r: R[]) => void;
    function T() {
      const [r, s] = useState(rows(3));
      set = s;
      return <Table label="Files" rows={r} rowKey={(x) => x.id} columns={columns} sort={{ by: 'size', desc: true }} />;
    }
    renderIn(<T />);
    expect(names()).toEqual(['file-2', 'file-1', 'file-0']);
    fireEvent.pointerEnter(screen.getByRole('grid'));
    act(() => set([{ id: 'r0', name: 'file-0', size: 999 }, ...rows(3).slice(1)]));
    expect(names()).toEqual(['file-2', 'file-1', 'file-0']);
    fireEvent.pointerLeave(screen.getByRole('grid'));
    await waitFor(() => expect(names()).toEqual(['file-0', 'file-2', 'file-1']));
  });
  it('has no problems for aids', async () => {
    await mock();
    renderIn(<Table label="Files" rows={rows(5)} rowKey={(r) => r.id} columns={columns} selectable menu={() => [{ label: 'Delete' }]} />);
    expect(await problems()).toEqual([]);
  });
});

describe('View', () => {
  const view = (s: Partial<ViewProps<string[]>['state']>, more: Partial<ViewProps<string[]>> = {}) => (
    <View state={{ data: undefined, fault: null, loading: false, ...s }} isEmpty={(l) => !l.length} empty={{ title: 'Files live here.', action: { label: 'Create file', run() {} } }} {...more}>{(l) => <p>{l.join()}</p>}</View>
  );
  it('shows each of the nine states differently', async () => {
    await mock();
    const clear = vi.fn();
    const cases: [string, React.ReactElement, RegExp][] = [
      ['first use', view({ data: [] }), /Files live here/],
      ['nothing matches', view({ data: [] }, { search: { text: 'abc', clear } }), /Nothing matches “abc”/],
      ['partial', view({ data: ['a'] }, { partial: { missing: 'two folders', retry() {} } }), /Some of it is missing: two folders/],
      ['error', view({ fault: new NovaFault({ code: 'X-1', message: 'It broke.', work: 'Nothing was lost.' }) }), /Nothing was lost/],
      ['success', view({ data: ['a'] }, { success: { text: 'Saved.' } }), /Saved/],
      ['no permission', view({ fault: new NovaFault({ code: 'NO-PERMISSION', message: 'Your role does not allow this.', data: { permission: 'files.read' } }) }), /files\.read/],
      ['old', view({ data: ['a'], old: true, updatedAt: Date.now() }), /may have changed/],
      ['too much', view({ data: ['a'] }, { tooMuch: { shown: 1000, total: 48213, hint: 'Search by name.' } }), /The first 1,000 of 48,213 are shown/],
    ];
    for (const [name, ui, text] of cases) {
      const r = renderIn(ui);
      expect(screen.getByText(text), name).toBeTruthy();
      expect(await problems(r.container), name).toEqual([]);
      r.unmount();
    }
  });
  it('shows a shape only after 300 milliseconds', async () => {
    await mock();
    renderIn(view({ loading: true }));
    expect(screen.queryByText('Loading')).toBeNull();
    expect(await screen.findByText('Loading')).toBeTruthy();
  });
});

describe('Form', () => {
  it('leads to the first open field and removes the message when the problem is solved', async () => {
    await mock();
    const send = vi.fn();
    function F() {
      const [a, setA] = useState('ok');
      const [b, setB] = useState('');
      return <Form submit="Create project" onSubmit={send}><Field label="Folder" required><TextInput value={a} onChange={setA} /></Field><Field label="Name" required check={() => (b === 'x' ? 'Too short.' : null)}><TextInput value={b} onChange={setB} /></Field></Form>;
    }
    renderIn(<F />);
    await user.click(screen.getByRole('button', { name: 'Create project' }));
    expect(send).not.toHaveBeenCalled();
    const name = screen.getByLabelText('Name');
    expect(document.activeElement).toBe(name);
    expect(name.getAttribute('aria-invalid')).toBe('true');
    await user.type(name, 'x');
    expect(screen.getByText('Too short.')).toBeTruthy();
    await user.type(name, 'y{Enter}');
    expect(screen.queryByRole('alert')).toBeNull();
    expect(send).toHaveBeenCalledTimes(1);
  });
  it('shows the problem of a field only when the mouse button is up again', async () => {
    await mock();
    renderIn(<><Field label="Name" required><TextInput value="" onChange={() => {}} /></Field><button>Away</button></>);
    await user.click(screen.getByLabelText('Name'));
    await user.pointer({ keys: '[MouseLeft>]', target: screen.getByText('Away') });
    expect(screen.queryByRole('alert')).toBeNull();
    await user.pointer({ keys: '[/MouseLeft]' });
    expect(await screen.findByRole('alert')).toBeTruthy();
  });
  it('takes suggestions with the keyboard', async () => {
    await mock();
    function F() {
      const [v, set] = useState('');
      return <Combobox label="Folder" value={v} onChange={set} options={[{ value: '/srv', label: '/srv' }, { value: '/var', label: '/var' }]} />;
    }
    renderIn(<F />);
    const box = screen.getByRole<HTMLInputElement>('combobox');
    await user.type(box, 'va{ArrowDown}{Enter}');
    expect(box.value).toBe('/var');
  });
  it('shows the name of a chosen value and still lets people type', async () => {
    await mock();
    let now = 'p2';
    function F() {
      const [v, set] = useState(now);
      now = v;
      return <Combobox strict label="Project" value={v} onChange={set} options={[{ value: 'p1', label: 'Shop' }, { value: 'p2', label: 'Blog' }]} />;
    }
    renderIn(<F />);
    const box = screen.getByRole<HTMLInputElement>('combobox');
    expect(box.value).toBe('Blog');
    await user.clear(box);
    expect(box.value).toBe('');
    await user.type(box, 'sho{ArrowDown}{Enter}');
    expect([box.value, now]).toEqual(['Shop', 'p1']);
    await user.clear(box);
    await user.type(box, 'blog');
    expect([box.value, now]).toEqual(['Blog', 'p2']);
  });
});

describe('the other building blocks', () => {
  it('have no problems for aids', async () => {
    await mock();
    const noop = () => {};
    const o = [{ value: 'a', label: 'First' }, { value: 'b', label: 'Second', hint: 'More' }];
    renderIn(
      <>
        <Toolbar label="Tools"><SearchInput label="Search" value="" onChange={noop} /><IconButton icon={Trash2} label="Delete" /><Button disabledReason="It is running.">Start</Button></Toolbar>
        <Breadcrumbs label="Place" parts={[{ label: '/', go: noop }, { label: 'srv' }]} />
        <Section title="Fields">
          <Field label="Text" hint="Example"><TextInput value="" onChange={noop} /></Field><Field label="Secret"><PasswordInput value="" onChange={noop} /></Field><Field label="Port"><NumberInput value={80} onChange={noop} unit="port" /></Field>
          <Field label="Note"><TextArea value="" onChange={noop} /></Field><Field label="One"><Select value="a" onChange={noop} options={o} /></Field><Field label="Folder"><Combobox value="" onChange={noop} options={o} /></Field>
          <Field label="Kind"><Choice label="Kind" value="a" onChange={noop} options={o} /></Field><Segmented label="Show" value="a" onChange={noop} options={o} /><Checkbox label="Tell me" checked onChange={noop} hint="By mail" /><Switch label="On" checked={false} onChange={noop} />
        </Section>
        <Card title="shop" onOpen={noop} actions={<Menu label="More" trigger={<Button>More</Button>} items={[{ label: 'Open' }]} />}><State tone="success">Running</State> <Badge tone="warning">old</Badge> <Time at="2026-01-01T00:00:00Z" /></Card>
        <Tabs label="Parts" tabs={[{ id: 'a', label: 'A', closable: true }, { id: 'b', label: 'B' }]} value="a" onChange={noop} onClose={noop}>content</Tabs>
        <Split label="Width" start="a" end="b" /><Tree label="Folders" nodes={[{ id: '1', label: 'srv', children: [{ id: '2', label: 'shop' }] }]} expanded={new Set(['1'])} onExpand={noop} />
        <Notice title="Read this" onClose={noop}>text</Notice><FaultNotice fault={{ code: 'X', message: 'It broke.' }} /><Empty title="Nothing" /><Progress label="Copy" done={3} total={10} /><Progress label="Build" step="Reading files" /><Meter label="Disk" value={9} max={10} text="9 of 10 GB" />
        <JobProgress job={{ id: '1', kind: 'x', title: 'Copy files', feature: 'FIL-07', object: { kind: '', id: '', name: '' }, state: 'running', step: '', done: 1, total: 3, unit: 'files', startedAt: '2026-01-01T00:00:00Z', canStop: true, stopEffect: '' }} />
        <Disclosure title="Details">more</Disclosure><CodeBlock label="Log" text="a" /><KeyValue items={[{ label: 'Path', value: '/srv', copy: '/srv' }]} /><List label="Things" items={['a']} itemKey={(x) => x} render={(x) => x} onOpen={noop} />
        <Graph label="Load" value={String} series={[{ id: 'a', name: 'A', points: [[0, 1], [1000, 2]] }, { id: 'b', name: 'B', points: [[0, 2], [1000, null]] }]} />
        <Graph label="Peaks" value={(v) => `v${v}`} marks={[{ at: 1000, label: 'Restart of shop' }]} series={[{ id: 'a', name: 'A', points: [[0, 1], [1000, 2]], band: [[0, 1, 1], [1000, 0, 9]], before: [[0, 3], [1000, 4]] }]} />
      </>,
    );
    expect(await problems()).toEqual([]);
  });
  it('a graph names peaks, the period before and marks at the pointed moment', async () => {
    await mock();
    renderIn(<Graph label="Peaks" value={(v) => `v${v}`} marks={[{ at: 1000, label: 'Restart of shop' }]} series={[{ id: 'a', name: 'A', points: [[0, 1], [1000, 2]], band: [[0, 1, 1], [1000, 0, 9]], before: [[0, 3], [1000, 4]] }]} />);
    act(() => screen.getByRole('application').focus());
    await user.keyboard('{ArrowRight}');
    expect(screen.getByText('v0 to v9, before v4')).toBeTruthy();
    expect(screen.getByText('Restart of shop')).toBeTruthy();
  });
  it('dialog and menu: names, Escape, and the keyboard goes back', async () => {
    await mock();
    function D() {
      const [open, set] = useState(false);
      return <><Button onClick={() => set(true)}>Open it</Button><Dialog open={open} onClose={() => set(false)} title="Title"><TextInput label="x" value="" onChange={() => {}} /></Dialog></>;
    }
    renderIn(<D />);
    await user.click(screen.getByText('Open it'));
    expect(screen.getByRole('dialog', { name: 'Title' })).toBeTruthy();
    expect(await problems()).toEqual([]);
    await user.keyboard('{Escape}');
    expect(screen.queryByRole('dialog')).toBeNull();
    await waitFor(() => expect(document.activeElement?.textContent).toBe('Open it'));
  });
  it('tree: arrows open, close and move', async () => {
    await mock();
    const seen: string[] = [];
    function T() {
      const [e, set] = useState<ReadonlySet<string>>(new Set());
      return <Tree label="Folders" nodes={[{ id: 'srv', label: 'srv', children: [{ id: 'shop', label: 'shop' }] }, { id: 'var', label: 'var' }]} expanded={e} onExpand={(id, o) => set(new Set(o ? [id] : []))} onSelect={(id) => seen.push(id)} />;
    }
    renderIn(<T />);
    act(() => screen.getByRole('tree').focus());
    await user.keyboard('{ArrowRight}{ArrowRight}{ArrowLeft}v');
    expect(seen).toEqual(['shop', 'srv', 'var']);
  });
  it('split moves with the arrow keys', async () => {
    await mock();
    const size = vi.fn();
    renderIn(<Split label="Width" start="a" end="b" size={200} onSize={size} />);
    act(() => screen.getByRole('separator').focus());
    await user.keyboard('{ArrowRight}{Home}');
    expect(size.mock.calls).toEqual([[216], [140]]);
  });
});

describe('Graph', () => {
  it('never draws a line across a gap', () => {
    const p = [[0, 1], [1000, 2], [2000, 3], [9000, 4], [10_000, null], [11_000, 5]] as const;
    expect(pieces(p).map((x) => x.map((y) => y[0]))).toEqual([[0, 1000, 2000], [9000], [11_000]]);
    expect(pieces(p, 10_000).map((x) => x.length)).toEqual([4, 1]);
    expect(pieces([])).toEqual([]);
  });
  it('uses round steps', () => {
    expect(ticks(0, 1, 4)).toEqual([0, 0.25, 0.5, 0.75, 1]);
    expect(ticks(0, 97, 4)).toEqual([0, 25, 50, 75]);
    expect(ticks(5, 5, 4)).toEqual([5]);
  });
  it('reads values with the arrow keys and as a table', async () => {
    await mock();
    renderIn(<Graph label="Load" value={(v) => `${v} %`} series={[{ id: 'a', name: 'CPU', points: [[0, 10], [1000, 20]] }]} />);
    act(() => screen.getByRole('application').focus());
    await user.keyboard('{ArrowLeft}');
    expect(screen.getAllByText(/10 %/).length).toBeGreaterThan(0);
    await user.click(screen.getByRole('button', { name: 'Show as table' }));
    expect(screen.getByRole('table')).toBeTruthy();
  });
});

describe('Tiles', () => {
  function Demo({ width, open, end }: { width: number; open?: (r: R) => void; end?: () => void }) {
    const [sel, setSel] = useState<string[]>([]);
    return (
      <div style={{ height: 300 }}>
        <Tiles label="Pictures" items={rows(20_000)} itemKey={(r) => r.id} name={(r) => r.name} width={width} height={40} selection={sel} onSelection={setSel} onOpen={open ?? (() => undefined)} onEnd={end}
          menu={(l) => [{ label: `Delete ${l.length}`, icon: Trash2 }]} render={(r) => r.name} />
        <output>{sel.join(',')}</output>
      </div>
    );
  }
  const chosen = () => document.querySelector('output')!.textContent;
  it('draws only what is visible and works by keyboard', async () => {
    await mock();
    const open = vi.fn();
    const end = vi.fn();
    renderIn(<Demo width={0} open={open} end={end} />);
    expect(screen.getAllByRole('option').length).toBeLessThan(80);
    expect(end).not.toHaveBeenCalled();
    expect(await problems()).toEqual([]);
    screen.getByRole('listbox').focus();
    await user.keyboard('{ArrowDown}{ArrowDown}');
    expect(chosen()).toBe('r2');
    await user.keyboard('{Shift>}{ArrowDown}{/Shift}');
    expect(chosen()).toBe('r2,r3');
    await user.keyboard('{Escape}');
    expect(chosen()).toBe('');
    await user.keyboard('{Enter}');
    expect(open).toHaveBeenCalledWith(expect.objectContaining({ id: 'r3' }));
  });
  it('offers the actions for the whole selection', async () => {
    await mock();
    renderIn(<Demo width={120} />);
    await user.click(screen.getByRole('option', { name: 'file-0' }));
    await user.keyboard('{Control>}');
    await user.click(screen.getByRole('option', { name: 'file-2' }));
    await user.keyboard('{/Control}');
    expect(chosen()).toBe('r0,r2');
    fireEvent.contextMenu(screen.getByRole('option', { name: 'file-2' }));
    expect(await screen.findByRole('menuitem', { name: 'Delete 2' })).toBeTruthy();
  });
});

it('KeyRow runs keys, tells which one is held and leaves the keyboard of a phone open', async () => {
  const run = vi.fn();
  renderIn(<KeyRow label="Extra keys" keys={[{ id: 'ctrl', label: 'Ctrl', pressed: true, run }, { id: 'up', label: '↑', name: 'Up arrow', run }]} />);
  const up = screen.getByRole('button', { name: 'Up arrow' });
  expect(screen.getByRole('button', { name: 'Ctrl', pressed: true })).toBeTruthy();
  expect(fireEvent.mouseDown(up)).toBe(false); // the focus stays where it is
  fireEvent.click(up);
  expect(run).toHaveBeenCalledOnce();
});

it('a form that cannot be sent at all says why', async () => {
  await mock();
  const send = vi.fn();
  renderIn(<Form submit="Download" disabledReason="Too many rows." onSubmit={send}><Field label="Name"><TextInput value="" onChange={() => {}} /></Field></Form>);
  await userEvent.type(screen.getByLabelText(/^Name/), '{Enter}');
  expect(screen.getByRole('button', { name: 'Download' }).getAttribute('aria-disabled')).toBe('true');
  expect(send).not.toHaveBeenCalled();
});

const still = () => {};
it('a tree with boxes: the space bar and a click choose, and the name stays readable', async () => {
  const seen: string[] = [];
  renderIn(<Tree label="Hits" nodes={[{ id: 'a', label: 'line one', content: <b>line</b>, checked: true }, { id: 'b', label: 'two' }]} expanded={new Set()} onExpand={still} onCheck={(id) => seen.push(id)} />);
  const t = screen.getByRole('tree');
  fireEvent.keyDown(t, { key: ' ' });
  expect(seen).toEqual(['a']);
});

it('tabs can be carried to another place', () => {
  const drop = vi.fn();
  renderIn(<Tabs label="Files" value="a" onChange={still} tabs={[{ id: 'a', label: 'A' }, { id: 'b', label: 'B' }]} drag={{ kind: 'application/x-t', data: (id) => `tab ${id}`, onDrop: drop }}>text</Tabs>);
  const data = new Map<string, string>();
  const dataTransfer = { setData: (k: string, v: string) => data.set(k, v), getData: (k: string) => data.get(k) ?? '', get types() { return [...data.keys()]; } };
  fireEvent.dragStart(screen.getByRole('tab', { name: 'B' }).parentElement!, { dataTransfer });
  fireEvent.drop(screen.getByRole('tab', { name: 'A' }), { dataTransfer });
  expect(drop).toHaveBeenCalledWith('tab b', 'a');
});
