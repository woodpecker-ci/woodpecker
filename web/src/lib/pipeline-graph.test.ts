import { describe, expect, it } from 'vitest';

import { StepType } from '~/lib/api/types';
import type { PipelineStep, PipelineWorkflow } from '~/lib/api/types';

import { layoutGraph, stepDependencies, workflowDependencies } from './pipeline-graph';
import type { GraphNode } from './pipeline-graph';

function step(id: number, type: StepType, dependsOn?: string[]): PipelineStep {
  return {
    id,
    uuid: `${id}`,
    pipeline_id: 1,
    pid: id,
    ppid: 1,
    name: `step-${id}`,
    state: 'success',
    exit_code: 0,
    type,
    depends_on: dependsOn,
  };
}

function workflow(id: number, name: string, dependsOn?: string[]): PipelineWorkflow {
  return { id, pipeline_id: 1, pid: id, name, state: 'success', depends_on: dependsOn };
}

function node(id: number, dependsOn: number[] = [], height = 40): GraphNode {
  return { id, width: 100, height, anchor: 20, dependsOn };
}

describe('workflowDependencies', () => {
  it('resolves a dependency on a matrix workflow to all of its variants', () => {
    const dependencies = workflowDependencies([
      workflow(1, 'test'),
      workflow(2, 'test'),
      workflow(3, 'deploy', ['test', 'filtered-out']),
    ]);

    expect(dependencies.get(3)).toEqual([1, 2]);
    expect(dependencies.get(1)).toEqual([]);
  });
});

describe('stepDependencies', () => {
  it('chains steps by pid if no step uses depends_on', () => {
    const dependencies = stepDependencies([
      step(3, StepType.Commands),
      step(1, StepType.Clone),
      step(2, StepType.Commands),
    ]);

    expect(dependencies.get(1)).toEqual([]);
    expect(dependencies.get(2)).toEqual([1]);
    expect(dependencies.get(3)).toEqual([2]);
  });

  it('follows depends_on and starts the other steps after the clone step', () => {
    const dependencies = stepDependencies([
      step(1, StepType.Clone),
      step(2, StepType.Service),
      step(3, StepType.Commands),
      step(4, StepType.Plugin),
      step(5, StepType.Commands, ['step-3', 'step-4']),
    ]);

    expect(dependencies.get(2)).toEqual([1]);
    expect(dependencies.get(3)).toEqual([1]);
    expect(dependencies.get(4)).toEqual([1]);
    expect(dependencies.get(5)).toEqual([3, 4]);
  });
});

describe('layoutGraph', () => {
  it('returns an empty layout without nodes', () => {
    expect(layoutGraph([], 50, 10)).toEqual({ positions: new Map(), edges: [], width: 0, height: 0 });
  });

  it('places nodes in vertically centered columns after their last dependency', () => {
    const { positions, width, height } = layoutGraph([node(4, [2, 3]), node(1), node(2, [1]), node(3, [1])], 50, 10);

    expect(positions.get(1)).toEqual({ x: 0, y: 25 });
    expect(positions.get(2)).toEqual({ x: 150, y: 0 });
    expect(positions.get(3)).toEqual({ x: 150, y: 50 });
    expect(positions.get(4)).toEqual({ x: 300, y: 25 });
    expect({ width, height }).toEqual({ width: 400, height: 90 });
  });

  it('omits edges that are implied by another dependency', () => {
    const { edges } = layoutGraph([node(1), node(2, [1]), node(3, [1, 2])], 50, 10);

    expect(edges.map(({ from, to }) => [from, to])).toEqual([
      [1, 2],
      [2, 3],
    ]);
  });

  it('routes edges that skip a column around the nodes in between', () => {
    const { edges } = layoutGraph([node(1), node(2), node(3, [1]), node(4, [3, 2])], 50, 10);

    // node 3 covers y 20 to 60 in the middle column
    expect(edges.find(({ from, to }) => from === 2 && to === 4)?.path).toBe(
      'M 100 70 H 100 C 125 70 125 70 150 70 H 250 C 275 70 275 45 300 45',
    );
  });

  it('places nodes next to their dependencies to avoid crossing edges', () => {
    const { positions } = layoutGraph([node(1), node(2), node(3, [2]), node(4, [1])], 50, 10);

    expect(positions.get(4)!.y).toBeLessThan(positions.get(3)!.y);
  });

  it('does not loop endlessly on cycles', () => {
    expect(layoutGraph([node(1, [2]), node(2, [1])], 50, 10).positions.size).toBe(2);
  });
});
