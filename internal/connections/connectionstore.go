package connections

import (
	"fmt"
	kv1alpha1 "kubocd/api/v1alpha1"
	"sync"

	"github.com/go-logr/logr"
	"k8s.io/apimachinery/pkg/types"
)

type ConnectionStore interface {
	RegisterInterface(iface *kv1alpha1.Interface) error
	RegisterConnection(connection *kv1alpha1.Connection) error
	UnregisterInterface(ifaceName string)
	UnregisterConnection(connection types.NamespacedName)
}

type connectionStore struct {
	mutex                      sync.Mutex
	logger                     logr.Logger
	ifaceByName                map[string]*iface
	resolvedConnectionByNsName map[string]ResolvedConnection
}

var _ ConnectionStore = &connectionStore{}

func NewConnectionStore(log logr.Logger) ConnectionStore {
	ret := &connectionStore{
		logger: log,
	}

	ret.ifaceByName = make(map[string]*iface)
	ret.resolvedConnectionByNsName = make(map[string]ResolvedConnection)

	return ret
}

// ---------------------------------------------------------- Interface

func (c *connectionStore) RegisterInterface(iface *kv1alpha1.Interface) error {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	cc, ok := c.ifaceByName[iface.Name]
	if ok {
		if cc.generation == iface.Generation {
			// Already present
			c.logger.V(2).Info("connection already exists with same generation. Keep it", "interface", iface.Name)
			return nil
		}
	}
	// Delete it now, to ensure unexisting in case of error
	delete(c.ifaceByName, iface.Name)
	var err error
	cc, err = newIface(iface)
	if err != nil {
		return fmt.Errorf("error creating interface %s: %v", iface.Name, err)
	}
	c.logger.V(1).Info("registering interface", "interface", iface.Name)
	c.ifaceByName[iface.Name] = cc
	return nil
}

func (c *connectionStore) UnregisterInterface(ifaceName string) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	c.logger.V(1).Info("unregistering interface", "interface", ifaceName)
	delete(c.ifaceByName, ifaceName)
}

// ---------------------------------------------------------- Connection

func (c *connectionStore) RegisterConnection(connection *kv1alpha1.Connection) error {
	c.mutex.Lock()
	defer c.mutex.Unlock()

	nsName := types.NamespacedName{Namespace: connection.Namespace, Name: connection.Spec.Interface}.String()
	delete(c.resolvedConnectionByNsName, nsName) // To ensure unexisting in case of error
	iface := c.ifaceByName[connection.Spec.Interface]
	if iface == nil {
		return fmt.Errorf("interface %s not found", connection.Spec.Interface)
	}
	conn, err := newResolvedConnection(connection, iface)
	if err != nil {
		return fmt.Errorf("error creating connection: %w", err)
	}
	c.logger.V(1).Info("registering connection", "connexion", nsName)
	c.resolvedConnectionByNsName[nsName] = conn
	return nil
}

func (c *connectionStore) UnregisterConnection(connection types.NamespacedName) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	c.logger.V(1).Info("unregistering connection", "connection", connection.String())
	delete(c.resolvedConnectionByNsName, connection.String())
}
