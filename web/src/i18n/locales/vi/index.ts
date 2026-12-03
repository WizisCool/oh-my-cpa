import type { Catalog } from '../../catalog';
import agent from './agent';
import authFiles from './authFiles';
import config from './config';
import dashboard from './dashboard';
import insights from './insights';
import trends from './trends';
import ranking from './ranking';
import logs from './logs';
import models from './models';
import oauth from './oauth';
import plugins from './plugins';
import pricing from './pricing';
import apiConnections from './apiConnections';
import quota from './quota';
import resources from './resources';
import settings from './settings';
import routing from './routing';
import shell from './shell';
import system from './system';
import usageEvents from './usageEvents';

export default {
  ...agent,
  ...authFiles,
  ...config,
  ...dashboard,
  ...insights,
  ...trends,
  ...ranking,
  ...logs,
  ...models,
  ...oauth,
  ...plugins,
  ...pricing,
  ...apiConnections,
  ...quota,
  ...resources,
  ...settings,
  ...routing,
  ...shell,
  ...system,
  ...usageEvents,
} satisfies Catalog;
