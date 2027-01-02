import { StepType } from '~/lib/api/types';
import type { PipelineStep, PipelineWorkflow } from '~/lib/api/types';

export interface GraphNode {
  id: number;
  width: number;
  height: number;
  // vertical offset at which edges enter and leave the node
  anchor: number;
  dependsOn: number[];
}

export interface GraphEdge {
  from: number;
  to: number;
  path: string;
}

export interface GraphLayout {
  positions: Map<number, { x: number; y: number }>;
  edges: GraphEdge[];
  width: number;
  height: number;
}

interface Slot {
  // undefined for the placeholder of an edge that passes through a column
  node?: GraphNode;
  parents: Slot[];
  order: number;
  y: number;
}

/**
 * Maps every workflow to the ids of the workflows it waits for.
 * A dependency on a matrix workflow is a dependency on all of its variants.
 */
export function workflowDependencies(workflows: PipelineWorkflow[]): Map<number, number[]> {
  return new Map(
    workflows.map((workflow) => [
      workflow.id,
      workflows.filter((other) => workflow.depends_on?.includes(other.name)).map((other) => other.id),
    ]),
  );
}

/**
 * Maps every step to the ids of the steps it waits for, following the order the
 * compiler uses: clone steps one by one, then services and steps. Without any
 * `depends_on` the steps run one after another.
 */
export function stepDependencies(steps: PipelineStep[]): Map<number, number[]> {
  const sorted = steps.toSorted((a, b) => a.pid - b.pid);
  const clones = sorted.filter((step) => step.type === StepType.Clone);
  const services = sorted.filter((step) => step.type === StepType.Service);
  const others = sorted.filter((step) => step.type !== StepType.Clone && step.type !== StepType.Service);

  const dependencies = new Map<number, number[]>();
  const afterClone = clones.slice(-1).map((step) => step.id);

  const chain = (list: PipelineStep[], start: number[]) => {
    list.forEach((step, index) => dependencies.set(step.id, index === 0 ? start : [list[index - 1].id]));
  };

  chain(clones, []);
  services.forEach((step) => dependencies.set(step.id, afterClone));

  if (others.some((step) => (step.depends_on?.length ?? 0) > 0)) {
    others.forEach((step) => {
      const ids = others.filter((other) => step.depends_on?.includes(other.name)).map((other) => other.id);
      dependencies.set(step.id, ids.length > 0 ? ids : afterClone);
    });
  } else {
    chain(others, afterClone);
  }

  return dependencies;
}

/**
 * Places nodes in columns from left to right, each one right after the last of its dependencies.
 */
export function layoutGraph(nodes: GraphNode[], columnGap: number, rowGap: number): GraphLayout {
  const nodeById = new Map(nodes.map((node) => [node.id, node]));

  const ancestorsById = new Map<number, Set<number>>();
  const levels = new Map<number, number>();
  const visit = (node: GraphNode): void => {
    if (ancestorsById.has(node.id)) {
      return;
    }
    const ancestors = new Set<number>();
    // set before recursing, so unexpected cycles can not recurse endlessly
    ancestorsById.set(node.id, ancestors);
    let level = 0;
    for (const id of node.dependsOn) {
      const dependency = nodeById.get(id);
      if (dependency) {
        visit(dependency);
        ancestors.add(id);
        ancestorsById.get(id)!.forEach((ancestor) => ancestors.add(ancestor));
        level = Math.max(level, (levels.get(id) ?? 0) + 1);
      }
    }
    levels.set(node.id, level);
  };
  nodes.forEach(visit);

  const columns: Slot[][] = Array.from({ length: Math.max(-1, ...levels.values()) + 1 }, () => []);
  const slots = new Map<number, Slot>();
  const routes: { from: GraphNode; to: GraphNode; slots: Slot[] }[] = [];

  for (const node of nodes.toSorted((a, b) => levels.get(a.id)! - levels.get(b.id)!)) {
    const level = levels.get(node.id)!;
    const slot: Slot = { node, parents: [], order: 0, y: 0 };

    for (const id of new Set(node.dependsOn)) {
      const from = nodeById.get(id);
      const fromSlot = slots.get(id);
      // an edge that is already implied by another dependency only adds clutter
      const implied = node.dependsOn.some((other) => other !== id && ancestorsById.get(other)?.has(id));
      if (!from || !fromSlot || implied) {
        continue;
      }

      const route = [fromSlot];
      for (let column = levels.get(id)! + 1; column < level; column++) {
        const placeholder: Slot = { parents: [route.at(-1)!], order: 0, y: 0 };
        columns[column].push(placeholder);
        route.push(placeholder);
      }
      slot.parents.push(route.at(-1)!);
      routes.push({ from, to: node, slots: [...route, slot] });
    }

    slots.set(node.id, slot);
    columns[level].push(slot);
  }

  // order every column by the average position of its parents to avoid crossing edges
  let x = 0;
  const columnBounds = columns.map((column) => {
    const weights = new Map(
      column.map((slot) => [
        slot,
        slot.parents.reduce((sum, parent) => sum + parent.order, 0) / Math.max(slot.parents.length, 1),
      ]),
    );
    column.sort((a, b) => weights.get(a)! - weights.get(b)!);

    let y = 0;
    column.forEach((slot, order) => {
      slot.order = order;
      slot.y = y;
      y += (slot.node?.height ?? 0) + rowGap;
    });

    const left = x;
    const right = left + Math.max(0, ...column.map((slot) => slot.node?.width ?? 0));
    x = right + columnGap;
    return { left, right, height: y - rowGap };
  });

  // center the columns vertically
  const height = Math.max(0, ...columnBounds.map((column) => column.height));
  columns.forEach((column, index) => {
    const offset = (height - columnBounds[index].height) / 2;
    column.forEach((slot) => {
      slot.y += offset;
    });
  });

  const positions = new Map(
    nodes.map((node) => [node.id, { x: columnBounds[levels.get(node.id)!].left, y: slots.get(node.id)!.y }]),
  );

  const edges = routes.map(({ from, to, slots: route }) => {
    const firstColumn = levels.get(from.id)!;
    let y = route[0].y + from.anchor;
    let path = `M ${columnBounds[firstColumn].left + from.width} ${y}`;
    for (let i = 1; i < route.length; i++) {
      const start = columnBounds[firstColumn + i - 1].right;
      const end = columnBounds[firstColumn + i].left;
      const middle = (start + end) / 2;
      const nextY = route[i].y + (route[i].node?.anchor ?? 0);
      path += ` H ${start} C ${middle} ${y} ${middle} ${nextY} ${end} ${nextY}`;
      y = nextY;
    }
    return { from: from.id, to: to.id, path };
  });

  return { positions, edges, width: Math.max(0, x - columnGap), height };
}
