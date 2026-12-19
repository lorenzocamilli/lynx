interface PendingRequest {
  id: string;
  response?: object | null;
}

// Work on the clicked snapshot, not items arriving while mutations are pending.
// Stop on failure: successful items are removed, while remaining items can be retried.
export default async function dropInterceptedRequests(
  requests: readonly PendingRequest[],
  cancelRequest: (id: string) => Promise<boolean>,
  cancelResponse: (id: string) => Promise<boolean>,
  onDropped: (id: string) => void
): Promise<void> {
  for (const request of requests) {
    const success = await (request.response ? cancelResponse(request.id) : cancelRequest(request.id));
    if (!success) throw new Error(`Could not drop intercepted item ${request.id}.`);
    onDropped(request.id);
  }
}
