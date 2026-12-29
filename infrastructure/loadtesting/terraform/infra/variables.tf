variable "tag" {
  description = "The tag to deploy. This would be the same as the branch name"
  default     = "v4.76.1"
}

variable "fleet_task_count" {
  description = "The total number (max) that ECS can scale Fleet containers up to"
  type        = number
  default     = 5

  validation {
    condition     = var.fleet_task_count >= 0
    error_message = "var.fleet_task_count must be greater than or equal to 0."
  }
}

variable "fleet_task_memory" {
  description = "The memory configuration for Fleet containers"
  type        = number
  default     = 4096
}

variable "fleet_task_cpu" {
  description = "The CPU configuration for Fleet containers"
  type        = number
  default     = 512
}

variable "database_instance_size" {
  description = "The instance size for Aurora database instances"
  type        = string
  default     = "db.t4g.medium"
}

variable "database_instance_count" {
  description = "The number of Aurora database instances"
  type        = number
  default     = 2

  validation {
    condition     = var.database_instance_count >= 1
    error_message = "var.database_instance_count must be greater than or equal to 1."
  }
}

variable "mysql_max_open_conns" {
  description = "Max open MySQL connections per Fleet container, applied to both the writer and read-replica pools. A single Aurora instance sees roughly fleet_task_count * mysql_max_open_conns, up to 2x that on one instance during a failover or with no read replicas (when reader traffic falls back to the writer)."
  type        = number
  default     = 10

  validation {
    condition     = var.mysql_max_open_conns > 0
    error_message = "var.mysql_max_open_conns must be greater than 0 (0 means unlimited in database/sql, which can exhaust Aurora max_connections)."
  }
}

variable "redis_instance_size" {
  description = "The instance size for Elasticache nodes"
  type        = string
  default     = "cache.t4g.micro"
}

variable "redis_instance_count" {
  description = "The number of Elasticache nodes"
  type        = number
  default     = 3

  validation {
    condition     = var.redis_instance_count >= 1
    error_message = "var.redis_instance_count must be greater than or equal to 1."
  }
}

variable "redis_max_open_conns" {
  description = "Max open Redis connections per Fleet container, also used as max idle. With no conn wait timeout, requests fail with \"connection pool exhausted\" once the pool is full."
  type        = number
  default     = 500

  validation {
    condition     = var.redis_max_open_conns > 0
    error_message = "var.redis_max_open_conns must be greater than 0 (it also sets max idle conns, and 0 idle conns means a new Redis connection per command)."
  }
}

# Optional Valkey support. Defaults keep Redis 7.1. For Valkey, set all three, e.g.:
#   -var=redis_engine=valkey -var=redis_engine_version=8.0 -var=redis_parameter_group_family=valkey8
variable "redis_engine" {
  description = "The Elasticache engine to use: \"redis\" or \"valkey\"."
  type        = string
  default     = "redis"

  validation {
    condition     = contains(["redis", "valkey"], var.redis_engine)
    error_message = "var.redis_engine must be either \"redis\" or \"valkey\"."
  }
}

variable "redis_engine_version" {
  description = "The Elasticache engine version (e.g. \"7.1\" for Redis, \"8.0\" for Valkey)."
  type        = string
  default     = "7.1"
}

variable "redis_parameter_group_family" {
  description = "The Elasticache parameter group family (e.g. \"redis7\", \"valkey7\", \"valkey8\"). Must match the engine and version."
  type        = string
  default     = "redis7"

  # Family must match the engine ("redis*" / "valkey*"). Versions aren't pinned here;
  # bad version/family pairs fail at apply. Find valid pairs with:
  #   aws elasticache describe-cache-engine-versions --engine <engine>
  validation {
    condition     = startswith(var.redis_parameter_group_family, var.redis_engine)
    error_message = "var.redis_parameter_group_family must match var.redis_engine: use a \"redis*\" family (e.g. redis7) for the \"redis\" engine, or a \"valkey*\" family (e.g. valkey7, valkey8) for the \"valkey\" engine."
  }
}

variable "enable_otel" {
  description = "Enable OpenTelemetry tracing with SigNoz. Tracing is disabled when false"
  type        = bool
  default     = false
}

variable "enable_websocket_transport" {
  description = "Enable the agent WebSocket transport, with live query, orbit config and osquery config notifications over it. Agents poll as before when false"
  type        = bool
  default     = true
}

variable "enable_osquery_config_caching" {
  description = "Enable osquery config caching (ETags, ETags in Redis and the in-memory cache), as on managed cloud. Fleet builds every osquery config from the database when false"
  type        = bool
  default     = true
}

variable "apple_apns_mock_cpu" {
  description = "Fargate CPU units for each mock APNs task."
  type        = number
  default     = 1024
}

variable "apple_apns_mock_memory" {
  description = "Fargate memory (MiB) for each mock APNs task. GOMEMLIMIT is derived from this at 90%."
  type        = number
  default     = 2048
}

variable "apple_apns_mock_redis_instance_size" {
  description = "Node type for the mock APNs Redis."
  type        = string
  default     = "cache.t4g.small"
}

variable "apple_apns_mock_redis_instance_count" {
  description = "Nodes in the mock APNs Redis. Extra nodes are read replicas, and every operation here is a write to the primary, so they add failover rather than throughput."
  type        = number
  default     = 1

  validation {
    condition     = var.apple_apns_mock_redis_instance_count >= 1
    error_message = "var.apple_apns_mock_redis_instance_count must be greater than or equal to 1."
  }
}

variable "apple_apns_mock_instance_count" {
  description = "Number of mock APNs instances. They share state through Redis, so Fleet can push to any of them. Plan on 75k-100k SSE connections per instance."
  type        = number
  default     = 1
}

variable "enable_apple_mdm" {
  description = <<-EOT
    Spin up the mock Apple APNs push server and point the Fleet server's
    pushes at it. When false, pushes are disabled outright
    (FLEET_DEV_MDM_APPLE_DISABLE_PUSH) so that a loadtest never sends traffic
    to real Apple infrastructure.
  EOT
  type        = bool
  default     = false
}
