import ELK, { type ElkNode } from "elkjs/lib/elk-api";
import ElkWorker from "elkjs/lib/elk-worker.min.js?worker";

/**
 * Lays out one graph in a worker of its own, which ends with the answer. Rejects when the worker cannot be
 * started, fails to load or throws, so a caller is never left waiting and a second call starts a new worker.
 */
export function layoutGraph(graph: ElkNode): Promise<ElkNode> {
  return new Promise((resolve, reject) => {
    let worker: Worker | undefined;
    const settle = (done: () => void) => {
      worker?.terminate();
      done();
    };
    const elk = new ELK({
      workerFactory: () => {
        worker = new ElkWorker();
        // ELK itself never hears of a worker that did not load, and its promise would stay pending.
        worker.addEventListener("error", () => settle(() => reject(new Error("the layout worker failed"))));
        return worker;
      },
    });
    elk.layout(graph).then(
      (laidOut) => settle(() => resolve(laidOut)),
      (error: unknown) => settle(() => reject(error)),
    );
  });
}
