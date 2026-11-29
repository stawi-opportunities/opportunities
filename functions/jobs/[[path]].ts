// /jobs/<slug>/: server-rendered job page (see _lib/detail.ts).
import { detailHandler } from '../_lib/detail';

export const onRequest = detailHandler('job');
