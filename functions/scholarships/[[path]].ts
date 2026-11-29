// /scholarships/<slug>/: server-rendered scholarship page (see _lib/detail.ts).
import { detailHandler } from '../_lib/detail';

export const onRequest = detailHandler('scholarship');
