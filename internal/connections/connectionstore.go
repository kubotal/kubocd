package connections

import (
	"fmt"
	kv1alpha1 "kubocd/api/v1alpha1"
	"sync"

	"github.com/go-logr/logr"
	"k8s.io/apimachinery/pkg/types"
)

type ConnectionStore interface {
	RegisterConnectionClass(connectionClass *kv1alpha1.ConnectionClass) error
	RegisterConnection(connection *kv1alpha1.Connection) error
	UnregisterConnectionClass(connectionClassName string)
	UnregisterConnection(connection types.NamespacedName)

	//GetConnectionClass(connectionClass string) ConnectionClass
}

type connectionStore struct {
	mutex                 sync.Mutex
	logger                logr.Logger
	connectionClassByName map[string]*connectionClass
	connectionByNsName    map[string]Connection
}

var _ ConnectionStore = &connectionStore{}

func NewConnectionStore(log logr.Logger) ConnectionStore {
	ret := &connectionStore{
		logger: log,
	}

	ret.connectionClassByName = make(map[string]*connectionClass)

	return ret
}

// ---------------------------------------------------------- ConnectionClass

func (c *connectionStore) RegisterConnectionClass(connectionClass *kv1alpha1.ConnectionClass) error {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	cc, ok := c.connectionClassByName[connectionClass.Name]
	if ok {
		if cc.generation == connectionClass.Generation {
			// Already present
			c.logger.V(2).Info("connection already exists with same generation. Keep it", "connectionClass", connectionClass.Name)
			return nil
		}
	}
	// Delete it now, to ensure unexisting in case of error
	delete(c.connectionClassByName, connectionClass.Name)
	var err error
	cc, err = newConnectionClass(connectionClass)
	if err != nil {
		return fmt.Errorf("error creating connection class %s: %v", connectionClass.Name, err)
	}
	c.logger.V(1).Info("registering connection class", "connectionClass", connectionClass.Name)
	c.connectionClassByName[connectionClass.Name] = cc
	return nil
}

func (c *connectionStore) UnregisterConnectionClass(connectionClassName string) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	c.logger.V(1).Info("unregistering connection class", "connectionClass", connectionClassName)
	delete(c.connectionClassByName, connectionClassName)
}

//func (c *connectionStore) GetConnectionClass(connectionClass string) ConnectionClass {
//	c.mutex.Lock()
//	defer c.mutex.Unlock()
//	return c.connectionClassByName[connectionClass]
//}

// ---------------------------------------------------------- Connection

func (c *connectionStore) RegisterConnection(connection *kv1alpha1.Connection) error {
	c.mutex.Lock()
	defer c.mutex.Unlock()

	nsName := types.NamespacedName{Namespace: connection.Namespace, Name: connection.Spec.ConnectionClass}.String()
	delete(c.connectionByNsName, nsName) // To ensure unexisting in case of error
	connectionClass := c.connectionClassByName[connection.Spec.ConnectionClass]
	if connectionClass == nil {
		return fmt.Errorf("connection class %s not found", connection.Spec.ConnectionClass)
	}
	conn, err := newConnection(connection, connectionClass)
	if err != nil {
		return fmt.Errorf("error creating connection: %w", err)
	}
	c.connectionByNsName[nsName] = conn
	return nil
}

func (c *connectionStore) UnregisterConnection(connection types.NamespacedName) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	c.logger.V(1).Info("unregistering connection", "connection", connection.String())
	delete(c.connectionByNsName, connection.String())
}
